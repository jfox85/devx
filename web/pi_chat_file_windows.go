//go:build windows

package web

import "os"

// Chat bridges run on Unix hosts only.
func openConfinedFile(root, rel string) (*os.File, error) { return nil, errPiChatFileDenied }
