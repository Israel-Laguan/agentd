package sandbox

func (e *BashExecutor) resourceLimits() ResourceLimits {
	limits := e.Limits
	if limits.AddressSpaceBytes == 0 {
		limits.AddressSpaceBytes = 2 * 1024 * 1024 * 1024
	}
	if limits.CPUSeconds == 0 {
		limits.CPUSeconds = 600
	}
	if limits.OpenFiles == 0 {
		limits.OpenFiles = 1024
	}
	if limits.Processes == 0 {
		limits.Processes = 256
	}
	return limits
}

func toKilobytes(bytes uint64) uint64 {
	if bytes == 0 {
		return 0
	}
	return bytes / 1024
}
