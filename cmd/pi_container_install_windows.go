//go:build windows

package cmd

import "fmt"

func installContainerPiChat(string) error {
	return fmt.Errorf("container Pi Chat currently requires a Unix host")
}
