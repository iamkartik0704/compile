package workspaceagent

import (
	"crypto/rand"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
)

var errStale = errors.New("the file changed since the task snapshot; rerun the task before applying this edit")

// Apply is called by the review UI only. The task loop never writes the checkout.
func Apply(dir string, edit Edit) error {
	if !permittedPath(edit.Path) || !textFile([]byte(edit.Before)) || !textFile([]byte(edit.After)) {
		return errors.New("invalid workspace proposal")
	}
	root, err := os.OpenRoot(dir)
	if err != nil {
		return err
	}
	defer root.Close()
	parent := path.Dir(edit.Path)
	if edit.New {
		_, err := inspectPath(root, edit.Path)
		if !errors.Is(err, fs.ErrNotExist) || edit.Before != "" {
			return errStale
		}
		if err := root.MkdirAll(parent, 0o755); err != nil {
			return err
		}
		f, err := root.OpenFile(edit.Path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
		if err != nil {
			return err
		}
		if err := writeAndClose(f, edit.After); err != nil {
			_ = root.Remove(edit.Path)
			return err
		}
		return nil
	}

	before, err := readRegular(root, edit.Path, maxTextFile)
	if err != nil || string(before.content) != edit.Before {
		return errStale
	}
	temp := path.Join(parent, ".compile-edit-"+rand.Text())
	file, err := root.OpenFile(temp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, before.mode)
	if err != nil {
		return err
	}
	defer root.Remove(temp)
	if err := writeAndClose(file, edit.After); err != nil {
		return err
	}
	current, err := readRegular(root, edit.Path, maxTextFile)
	if err != nil || string(current.content) != edit.Before || before.mode != current.mode {
		return errStale
	}
	return root.Rename(temp, edit.Path)
}

func writeAndClose(file *os.File, content string) error {
	_, err := io.WriteString(file, content)
	return errors.Join(err, file.Close())
}
