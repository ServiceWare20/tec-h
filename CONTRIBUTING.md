# Contributing

You need Go (the version in `go.mod`), make and a POSIX shell.

```sh
go build -o tec-h .
make test           # go test -race ./...
make test-install   # the installer and release script tests
```

Run both before you open a pull request. CI runs the same on Linux and macOS.

`make snapshot` builds the release archives locally with goreleaser, which needs Go 1.27.4 or newer. With Go's default `GOTOOLCHAIN=auto`, the first run downloads that toolchain; with `GOTOOLCHAIN=local` it stops with `requires go >= 1.27.4`.

Tests must not use personal data. Use stand-ins for names, machine labels, paths and accounts (`alice`, `box-1`, `/home/user`), and never run tec-h against your real home folder in a test: point `HOME` at a temp folder.

Keep changes small and say in the pull request what you tested. No sign-off is needed.

By contributing you agree that your work is released under the MIT License (see LICENSE).
