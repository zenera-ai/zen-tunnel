package tunnel

import "runtime"

func platform() string {
	return runtime.GOOS + "/" + runtime.GOARCH
}
