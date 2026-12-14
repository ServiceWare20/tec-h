package term

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

var (
	// Same rules as internal/ghostty (kept standalone in each package).
	threadRe = regexp.MustCompile(`^[A-Za-z0-9:_-]{1,128}$`)
	labelRe  = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$`)
)

// checkArgv ensures every element is valid UTF-8 and contains no control rune (C0, DEL, C1).
func checkArgv(argv []string) error {
	if len(argv) == 0 || argv[0] == "" {
		return errors.New("empty executable path")
	}
	for _, s := range argv {
		if !utf8.ValidString(s) || strings.ContainsFunc(s, unicode.IsControl) {
			return errors.New("path contains a control character")
		}
	}
	return nil
}

// Argv validates the inputs and returns the command argv to open a chat in tec-h.
func Argv(exe, threadID, machine, project string, readOnly bool) ([]string, error) {
	if !threadRe.MatchString(threadID) {
		return nil, fmt.Errorf("bad thread id %q", threadID)
	}
	if !labelRe.MatchString(machine) {
		return nil, fmt.Errorf("bad machine label %q", machine)
	}
	argv := []string{exe, threadID, "--machine", machine}
	if project != "" {
		argv = append(argv, "--project", project)
	}
	if readOnly {
		argv = append(argv, "--read-only")
	}
	if err := checkArgv(argv); err != nil {
		return nil, err
	}
	return argv, nil
}
