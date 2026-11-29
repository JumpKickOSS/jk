package proc

import "golang.org/x/sys/unix"

func darwinPressure() (uint32, bool) {
	v, err := unix.SysctlUint32("kern.memorystatus_vm_pressure_level")
	return v, err == nil
}
