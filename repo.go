package main

import (
	"regexp"
	"runtime/debug"
	"strings"
)

// ownerRe is a GitHub user or org name: 1-39 letters, digits and single inner hyphens.
var ownerRe = regexp.MustCompile(`^[A-Za-z0-9](?:-?[A-Za-z0-9]){0,38}$`)

// repoFromModule gives "<owner>/tec-h" for the module path github.com/<owner>/tec-h, the only form a release build has.
func repoFromModule(path string) (string, bool) {
	owner, ok := strings.CutPrefix(path, "github.com/")
	if !ok {
		return "", false
	}
	owner, ok = strings.CutSuffix(owner, "/tec-h")
	// the regex alone allows 77 characters (39 pairs); GitHub caps the name at 39
	if !ok || len(owner) > 39 || !ownerRe.MatchString(owner) {
		return "", false
	}
	return owner + "/tec-h", true
}

// releaseRepo is this build's GitHub home, or "" for a build from source (module t3c). Only main calls it.
func releaseRepo() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return ""
	}
	repo, _ := repoFromModule(info.Main.Path)
	return repo
}
