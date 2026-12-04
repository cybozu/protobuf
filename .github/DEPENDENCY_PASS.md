Monthly dependency pass for cybozu/protobuf. Each row is a Claude Code skill that
opens a pull request for review as usual. Run them from a clone of this repository,
in this order: the Go version first, because the other updates are checked against it.

- [ ] Go version (`go` and `toolchain` lines of go.mod): `claude /update-go`
- [ ] Go modules: `claude /update-go-deps`
- [ ] aqua-managed tools (buf, GoReleaser), the registry ref and aqua itself:
      `claude /update-aqua-deps`
- [ ] GitHub Actions: `claude /update-actions-deps`

Every skill chooses only releases published at least 72 hours ago, and reviews the
upstream changes before it updates anything. GitHub official actions are referenced
by major tags (`@v6`), so their minor and patch releases are used as soon as GitHub
moves the tag; the actions skill handles their major versions only.

When a pin stays behind this month, note both versions and the reason in a comment.
A ticked box with no pull request behind it otherwise looks the same whether the pin
was current or the update was put off.

Close this issue once every box is ticked, or once the remaining work has moved to an
issue of its own.
