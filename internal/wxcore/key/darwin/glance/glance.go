package glance

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/SichangHe/vx/internal/errors"
	"github.com/rs/zerolog/log"
)

// FIXME 按照 region 读取效率较低，512MB 内存读取耗时约 18s(darwin 24)

const (
	MaxWorkers        = 8
	MinChunkSize      = 4 * 1024 * 1024 // 4MB
	ChunkOverlapBytes = 1024            // Greater than all offsets
	ChunkMultiplier   = 2               // Number of chunks = MaxWorkers * ChunkMultiplier
)

type Glance struct {
	PID        uint32
	MemRegions []MemRegion
	data       []byte
}

func NewGlance(pid uint32) *Glance {
	return &Glance{PID: pid}
}

// 🧑 "Fix chatlog": collect every scanned region, not just the first, so a dump
// covers the whole heap the key search looks at.
func (g *Glance) Read() ([]byte, error) {
	if g.data != nil {
		return g.data, nil
	}

	ch := make(chan []byte, 200)
	collected := make(chan []byte, 1)
	go func() {
		var buf []byte
		for chunk := range ch {
			buf = append(buf, chunk...)
		}
		collected <- buf
	}()

	err := g.Read2Chan(context.Background(), ch)
	close(ch)
	buf := <-collected
	if err != nil {
		return nil, err
	}
	g.data = buf
	return g.data, nil
}

// Read2Chan reads memory regions and sends them to a channel in chunks
// If a region is larger than MinChunkSize, it will be split into multiple chunks
// This function processes regions as they are read (streaming), not waiting for all regions to complete
func (g *Glance) Read2Chan(ctx context.Context, memoryChannel chan<- []byte) error {
	regions, err := GetVmmap(g.PID)
	if err != nil {
		return err
	}
	g.MemRegions = MemRegionsFilter(regions)

	if len(g.MemRegions) == 0 {
		return errors.ErrNoMemoryRegionsFound
	}

	// Read all regions using a single lldb instance and process them as they arrive

	if err := g.streamReadRegions(ctx, g.MemRegions, memoryChannel); err != nil {
		return err
	}

	log.Info().Msgf("read memory completed, region length: %d", len(g.MemRegions))
	return nil
}

// processMemoryRegion processes a single memory region and sends chunks to channel
func (g *Glance) processMemoryRegion(ctx context.Context, memory []byte, regionStart uint64, memoryChannel chan<- []byte) error {
	totalSize := len(memory)

	// If memory is small enough, send it as a single chunk
	if totalSize <= MinChunkSize {
		select {
		case memoryChannel <- memory:
			log.Debug().Msgf("Memory region 0x%x sent as a single chunk for analysis", regionStart)
		case <-ctx.Done():
			return ctx.Err()
		}
		return nil
	}

	// Split large regions into chunks
	chunkCount := MaxWorkers * ChunkMultiplier

	// Calculate chunk size based on fixed chunk count
	chunkSize := totalSize / chunkCount
	if chunkSize < MinChunkSize {
		// Reduce number of chunks if each would be too small
		chunkCount = totalSize / MinChunkSize
		if chunkCount == 0 {
			chunkCount = 1
		}
		chunkSize = totalSize / chunkCount
	}

	// Process memory in chunks from end to beginning
	for i := chunkCount - 1; i >= 0; i-- {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
			// Calculate start and end positions for this chunk
			start := i * chunkSize
			end := (i + 1) * chunkSize

			// Ensure the last chunk includes all remaining memory
			if i == chunkCount-1 {
				end = totalSize
			}

			// Add overlap area to catch patterns at chunk boundaries
			if i > 0 {
				start -= ChunkOverlapBytes
				if start < 0 {
					start = 0
				}
			}

			chunk := memory[start:end]

			log.Debug().
				Int("chunk_index", i+1).
				Int("total_chunks", chunkCount).
				Int("chunk_size", len(chunk)).
				Str("start_offset", fmt.Sprintf("%X", start)).
				Str("end_offset", fmt.Sprintf("%X", end)).
				Str("region", fmt.Sprintf("0x%x", regionStart)).
				Msg("Processing memory chunk")

			select {
			case memoryChannel <- chunk:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}

	return nil
}

// 🧑 "Fix chatlog": attach once and dump every region through a single lldb
// batch command file, then collect the files. One attach avoids the ~15s attach
// cost per region, and batch execution is reliable where feeding commands to an
// interactive lldb over stdin silently dropped every read after the first.
func (g *Glance) streamReadRegions(ctx context.Context, regions []MemRegion, memoryChannel chan<- []byte) error {
	if len(regions) == 0 {
		return nil
	}

	tmpDir, err := os.MkdirTemp("", "chatlog_mem")
	if err != nil {
		return errors.CreatePipeFileFailed(err)
	}
	defer os.RemoveAll(tmpDir)

	var cmds strings.Builder
	cmds.WriteString("settings set interpreter.stop-command-source-on-error false\n")
	cmds.WriteString(fmt.Sprintf("process attach --pid %d\n", g.PID))
	regionFiles := make([]string, len(regions))
	for i, region := range regions {
		regionFiles[i] = filepath.Join(tmpDir, fmt.Sprintf("r_%x", region.Start))
		cmds.WriteString(fmt.Sprintf("memory read --binary --force --outfile %s --count %d 0x%x\n",
			regionFiles[i], region.End-region.Start, region.Start))
	}
	cmds.WriteString("detach\nquit\n")

	cmdPath := filepath.Join(tmpDir, "cmds.txt")
	if err := os.WriteFile(cmdPath, []byte(cmds.String()), 0600); err != nil {
		return errors.CreatePipeFileFailed(err)
	}

	// arch -arm64 forces the native debugserver; the translated x86_64 one
	// cannot attach to the app running under Rosetta.
	log.Debug().Msgf("dumping %d regions via lldb batch", len(regions))
	cmd := exec.CommandContext(ctx, "arch", "-arm64", "lldb", "--batch", "-s", cmdPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Debug().Err(err).Msgf("lldb output: %s", out)
	}

	for i, region := range regions {
		select {
		case <-ctx.Done():
			return ctx.Err()
		default:
		}
		data, err := os.ReadFile(regionFiles[i])
		if err != nil || len(data) == 0 {
			continue // lldb could not read this region.
		}
		if err := g.processMemoryRegion(ctx, data, region.Start, memoryChannel); err != nil {
			return err
		}
	}
	return nil
}
