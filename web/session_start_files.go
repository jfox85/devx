package web

import (
	"encoding/base64"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"github.com/jfox85/devx/session"
	"github.com/jfox85/devx/web/imagepolicy"
)

// startRequestMaxBytes fits the largest allowed prompt and files, as for a
// message with attachments in an open chat.
const startRequestMaxBytes = 5 << 20

// startFiles are the images and text files sent with a first prompt, in the
// form the chat bridge takes them.
type startFiles struct {
	Images      []piChatImage          `json:"images"`
	Attachments []piChatTextAttachment `json:"attachments"`
}

var unsafeFileNameChars = regexp.MustCompile(`[^A-Za-z0-9._-]+`)

// save writes the files to the session's uploads folder, which goes when the
// session is removed, and returns the paths its agent can read them at. Call
// it once the session exists and the files have been validated.
func (f startFiles) save(name string) ([]string, error) {
	if len(f.Images)+len(f.Attachments) == 0 {
		return nil, nil
	}
	agentDir := ""
	store, err := session.LoadSessions()
	if err != nil {
		return nil, err
	}
	sess := store.Sessions[name]
	if sess == nil {
		return nil, fmt.Errorf("session %q not found", name)
	}
	if sess.Target.Gatepost.Enabled {
		agentDir = "/root/.devx/uploads" // where Gatepost mounts the folder
	} else if sess.IsContainerized() {
		// Docker sessions mount no uploads folder, so there is no path to
		// give. The page then asks for the files to be added again.
		return nil, nil
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return nil, err
	}
	dir := filepath.Join(home, ".devx", "uploads", name)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	if agentDir == "" {
		agentDir = dir
	}
	var paths []string
	// The random prefix keeps names apart and makes any name a plain file.
	write := func(suffix string, data []byte) error {
		file := newRequestID() + suffix
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o600); err != nil {
			return err
		}
		paths = append(paths, filepath.Join(agentDir, file))
		return nil
	}
	for _, image := range f.Images {
		data, err := base64.StdEncoding.DecodeString(image.Data)
		if err != nil {
			return nil, err
		}
		if err := write(imagepolicy.MIMEToExt[image.MIMEType], data); err != nil {
			return nil, err
		}
	}
	for _, text := range f.Attachments {
		if err := write("-"+unsafeFileNameChars.ReplaceAllString(text.Name, "_"), []byte(text.Text)); err != nil {
			return nil, err
		}
	}
	return paths, nil
}
