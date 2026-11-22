//go:build !windows

package windows

import (
	"github.com/SichangHe/vx/internal/wxcore/model"
	"github.com/shirou/gopsutil/v4/process"
)

func initializeProcessInfo(p *process.Process, info *model.Process) error {
	return nil
}
