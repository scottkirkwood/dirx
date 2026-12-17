//go:build !windows

package dirx

import (
	"os"
	"syscall"
	"unsafe"
)

type winsize struct {
	Row    uint16
	Col    uint16
	Xpixel uint16
	Ypixel uint16
}

func termSizeFd(fd uintptr) (cols int, ok bool) {
	var ws winsize
	_, _, errno := syscall.Syscall(
		syscall.SYS_IOCTL,
		fd,
		uintptr(syscall.TIOCGWINSZ),
		uintptr(unsafe.Pointer(&ws)),
	)
	if errno != 0 {
		return 0, false
	}
	return int(ws.Col), true
}

func extractSysStat(info os.FileInfo) (uid, gid uint32, id devIno, hasID bool) {
	st, ok := info.Sys().(*syscall.Stat_t)
	if !ok || st == nil {
		return 0, 0, devIno{}, false
	}
	return st.Uid, st.Gid, devIno{dev: uint64(st.Dev), ino: uint64(st.Ino)}, true
}
