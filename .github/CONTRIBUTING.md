# Contributing to NestNAS

Thanks for helping! NestNAS's promise is **"anyone can turn a laptop into a NAS"**, so changes are judged by how well they serve non-technical users, and by safety.

Read [`AGENTS.md`](../AGENTS.md) before changing server code: it lists the hard constraints (standard library only, no frontend build for the dashboard) and the security rules every change must keep.

## Setup

You need:

- [Go 1.27.5 or newer](https://go.dev/dl/) (check with `go version`; many Linux package managers ship an older one)
- `git` and `make`
- `curl`, `python3` and `openssl` for the end-to-end tests

```bash
git clone https://github.com/<your-username>/NestNAS.git
cd NestNAS
make test      # go vet + unit tests
make lint      # code checks; the first run downloads and builds the linter
make smoke     # builds ./nestnas and runs the end-to-end tests twice (encryption off and on)
```

All three must pass before you change anything; if they don't, open an issue with the output.

### Run your own copy

Use a separate settings folder and ports, so you don't touch a NestNAS you already have installed:

```bash
make build
./nestnas serve --home /tmp/nestnas-dev --port 18080 --tls-port 18443 --setup-port 18081
```

Open <http://localhost:18080> and create the first account. Delete `/tmp/nestnas-dev` to start over. The dashboard is one file, `internal/web/index.html`, embedded in the program: rebuild and restart after editing it.

### Windows

Use **Git Bash** (comes with [Git for Windows](https://git-scm.com/download/win)). If `make` is missing, run the commands it would:

```bash
go vet ./... && go test ./...
go build -o nestnas.exe .
./scripts/smoke.sh ./nestnas.exe
SMOKE_ENCRYPT=1 ./scripts/smoke.sh ./nestnas.exe
```

### The other parts (only if your change touches them)

| Part | Folder | Needs | Build |
|---|---|---|---|
| Desktop app | `desktop/` | Linux: `libgtk-3-dev libwebkit2gtk-4.0-dev`. Windows: WebView2 (built into Windows 10 and 11) | `make desktop` |
| Android app | `android/` | JDK 17, Android SDK 34, Gradle 8.9 | `gradle -p android assembleDebug` |
| Website | `site/` | Node.js 22 | `cd site && npm install && npm run dev` |

CI builds all three on every pull request, so you can also rely on it.

### Dashboard checks

Pull requests that change `internal/web/` also run browser checks: every tab at phone and desktop widths, in both themes. They fail on script errors and content cut off at the right, list accessibility and tap-target warnings, and attach screenshots to the run. To run them yourself (Node.js 22):

```bash
make build
cd tests/ui && npm ci && npx playwright install chromium && npm run check
```

## Pull requests

1. Comment on the issue first and wait to be assigned, so two people don't do the same work. For anything without an issue, open one before starting.
2. Keep PRs focused: one issue per PR. Write `Fixes #123` in the description.
3. Include tests: unit tests for logic, and a check in `scripts/smoke.sh` for new or changed endpoints.
4. `make lint`, `make test` and `make smoke` must pass (CI runs them; tests also run on Windows).
5. User-visible change? Update `README.md` or `docs/GUIDE.md`.
6. Be honest in the PR description about what you could and could not test (other OSes, real phones, network drives). Add a screenshot for UI changes.

## Winter of Code

NestNAS takes part in two programs: [Winter of Code Social](https://woc.codesocial.tech) and [Winter of Code 2027](https://www.winterofcode.xyz). Each open issue states its difficulty and carries these labels:

- **`wocs`** and **`level 1`**, **`level 2`** or **`level 3`** for Winter of Code Social (2, 5 and 11 points).
- **`woc-2027`** for Winter of Code 2027.

How it works:

- **Register first.** For Winter of Code Social points, register at [woc.codesocial.tech](https://woc.codesocial.tech). Merged PRs from unregistered people are not counted.
- Comment on an issue to ask for it. Work on one assigned issue at a time.
- If you have no activity on an assigned issue for 7 days, it may be given to someone else.
- Questions go in the issue's comments, so others can learn from the answers.
- **Labels go on the PR.** A maintainer puts `wocs` and the level label on your PR before merging it, and the level is final once merged. You don't need to add them yourself.

### AI policy

AI tools are allowed, with conditions:

- You must have run, understood and be able to explain everything you submit. Expect to be asked about it in review.
- Say in the PR description if AI wrote a significant part of it.
- PRs that don't build, don't match the issue, or that you can't explain are closed.
- Passing off AI output you don't understand as your own work can lead to a report to the program organisers, which may reset your points.

## Good first areas

Besides the labelled issues:

- A terminal command to reset a forgotten password
- Sharing a folder between users
- macOS parity (health readings, real-device testing); Windows autostart and installer testing; a Windows desktop download
- Translations, UI polish and accessibility
- Packaging: Homebrew, winget

## Code of conduct

Be kind and constructive. Assume good intent. No harassment. See [`CODE_OF_CONDUCT.md`](CODE_OF_CONDUCT.md).
