//go:build !windows

package connect

func RunJobChild([]string) (bool, int) { return false, 0 }
