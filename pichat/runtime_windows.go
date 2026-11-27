//go:build windows

package pichat

import "os"

func runtimeOwned(info os.FileInfo) bool                   { return true }
func tryRuntimePublisher(dir string) (func(), bool, error) { return func() {}, false, nil }
