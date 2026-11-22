package chatlog

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"

	"github.com/SichangHe/vx/internal/wxcore"
	"github.com/SichangHe/vx/internal/wxcore/key/darwin/glance"
)

func init() {
	rootCmd.AddCommand(dumpmemoryCmd)
}

// 🧑 "Fix chatlog": stream each region straight to the output file instead of
// buffering the whole ~2.5GB heap in one []byte (that peaked near ~5GB during
// slice growth and got the process OOM-killed before it ever wrote the file).
// Also dropped the session.db copy + zip packaging: not needed for a local key
// hunt, and they only add I/O.
var dumpmemoryCmd = &cobra.Command{
	Use:   "dumpmemory",
	Short: "dump memory",
	Run: func(cmd *cobra.Command, args []string) {
		if runtime.GOOS != "darwin" {
			log.Info().Msg("dump memory only support macOS")
		}

		session := time.Now().Format("20060102150405")

		dir, err := os.Getwd()
		if err != nil {
			log.Fatal().Err(err).Msg("get current directory failed")
			return
		}
		log.Info().Msgf("current directory: %s", dir)

		if err = wxcore.Load(); err != nil {
			log.Fatal().Err(err).Msg("load app failed")
			return
		}
		accounts := wxcore.GetAccounts()
		if len(accounts) == 0 {
			log.Fatal().Msg("no app account found")
			return
		}

		log.Info().Msgf("found %d app account", len(accounts))
		for i, a := range accounts {
			log.Info().Msgf("%d. %s %d %s", i, a.FullVersion, a.PID, a.DataDir)
		}

		account := accounts[0]
		file := fmt.Sprintf("app_%s_%d_%s.bin", account.FullVersion, account.PID, session)
		path := filepath.Join(dir, file)
		log.Info().Msgf("dumping memory to %s", path)

		out, err := os.Create(path)
		if err != nil {
			log.Fatal().Err(err).Msg("create output file failed")
			return
		}
		defer out.Close()

		g := glance.NewGlance(account.PID)
		ch := make(chan []byte, 200)
		done := make(chan error, 1)
		go func() {
			var total int64
			for chunk := range ch {
				n, werr := out.Write(chunk)
				total += int64(n)
				if werr != nil {
					done <- werr
					return
				}
			}
			log.Info().Msgf("wrote %d bytes", total)
			done <- nil
		}()

		rerr := g.Read2Chan(context.Background(), ch)
		close(ch)
		werr := <-done
		if rerr != nil {
			log.Fatal().Err(rerr).Msg("read memory failed")
			return
		}
		if werr != nil {
			log.Fatal().Err(werr).Msg("write memory failed")
			return
		}

		log.Info().Msg("dump memory success")
	},
}
