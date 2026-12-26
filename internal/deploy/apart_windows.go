package deploy

import (
	"errors"
	"os/exec"
)

// Docktrine runs on Windows only to be worked on: there is no files' user.
var filesAccount = func() *account { return nil }

func runAs(*exec.Cmd, account) {}

func readableBy(account, ...string) ([]string, error) { return nil, errors.ErrUnsupported }
