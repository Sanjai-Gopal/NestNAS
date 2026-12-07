<p align="center"><img src="assets/brand/logo.png" width="200" alt="NestNAS"></p>

<p align="center"><b>Your own private cloud, on a laptop you already have.</b><br>
Your own self-hosted drive for files, images and videos, in one small program.</p>

<p align="center">
  <a href="https://github.com/Saransh-Jainbu/nestnas/releases/latest"><img alt="Latest release" src="https://img.shields.io/github/v/release/Saransh-Jainbu/nestnas?color=6dc8ff&labelColor=05080c"></a>
  <a href="https://github.com/Saransh-Jainbu/nestnas/actions/workflows/ci.yml"><img alt="CI" src="https://img.shields.io/github/actions/workflow/status/Saransh-Jainbu/nestnas/ci.yml?branch=main&label=tests&labelColor=05080c"></a>
  <a href="LICENSE"><img alt="MIT licence" src="https://img.shields.io/badge/licence-MIT-6dc8ff?labelColor=05080c"></a>
  <a href="https://nestnas.vercel.app"><img alt="Website" src="https://img.shields.io/badge/website-nestnas.vercel.app-6dc8ff?labelColor=05080c"></a>
</p>

<p align="center"><img src="assets/screenshots/files.png" alt="NestNAS photo gallery in the web dashboard" width="900"></p>

NestNAS turns a laptop, an old PC or a Raspberry Pi into a home NAS. Your files and photos stay on your own drive, and every phone and computer in the house can reach them. Setup takes two minutes in the browser, and everything after that happens in the same web page.

## Features

- **Files, everywhere:** a web file manager that works on any phone or computer, plus a network drive for Finder, Explorer and Linux.
- **Image and video backup:** back up images and videos from any device over Wi-Fi. It skips what's already there and never overwrites.
- **Photo search and people:** find photos by what's in them ("beach at sunset") and group them by face. All of it runs on your computer.
- **Encrypted:** AES-256 on the drive with one switch, and HTTPS (TLS 1.3) on your network.
- **Never lose a file:** trash, file versions and daily snapshots you can restore from.
- **Family-ready:** a private folder and storage limit for each person, plus share links that expire.
- **External drives:** use a USB drive, and unplug it any time; NestNAS waits and carries on.
- **Health and network:** live transfer speeds, drive health, and the devices on your network.
- **Away from home:** guided [Tailscale](https://tailscale.com) setup, with no port forwarding.
- **Updates in one click** from Settings, checked against the release checksums.

<table>
  <tr>
    <td width="50%"><img src="assets/screenshots/health.png" alt="Health: transfer speeds, processor and memory"></td>
    <td width="50%"><img src="assets/screenshots/snapshots.png" alt="Snapshots with daily snapshots turned on"></td>
  </tr>
</table>

## Install

```bash
curl -fsSL https://raw.githubusercontent.com/Saransh-Jainbu/nestnas/main/install.sh | sh      # Linux, macOS, Raspberry Pi
```
```powershell
irm https://raw.githubusercontent.com/Saransh-Jainbu/nestnas/main/install.ps1 | iex           # Windows
```

Then open **http://localhost:8080**. A two-minute setup asks for an admin name and password, how much space to share, where to keep files, and whether to encrypt them.

Prefer a download? Get the file for your device from the [latest release](https://github.com/Saransh-Jainbu/nestnas/releases/latest): Windows, Mac (Apple silicon and Intel), Linux, Raspberry Pi, and a Linux desktop app. See the [guide](docs/GUIDE.md#install) for which file to pick.

**On your phone:** open the address shown in **Connect & security**, install the certificate once, then *Add to Home Screen*. [Step-by-step](docs/GUIDE.md#connect-a-phone).

## FAQ

**What do I need?** Any laptop, PC or Raspberry Pi, running Windows, macOS or Linux. NestNAS is a single program that installs with one line. It's tested on Ubuntu Linux and Windows 11; the macOS and Raspberry Pi builds haven't been tried on real machines yet.

**Do my photos leave my house?** No. Photo search and face recognition run on your computer. The only download is the optional AI model, once.

**How is it different from Nextcloud or TrueNAS?** It's built for people who just want their own cloud working in minutes. TrueNAS and OpenMediaVault are for disk arrays (RAID, ZFS), and Nextcloud is a collaboration suite. NestNAS is deliberately simpler than both.

**Is it safe to rely on?** It's early software (pre-1.0) and well tested, but it has had no independent security audit, and it isn't RAID. Keep a second copy of anything irreplaceable. See the [known limitations](docs/GUIDE.md#known-limitations).

## Learn more

- [Guide](docs/GUIDE.md): downloads, phones, the network drive, external drives, smart search, updates, security
- [Security policy](SECURITY.md): the threat model, and how to report a vulnerability
- [Contributing](.github/CONTRIBUTING.md) and [AGENTS.md](AGENTS.md): code layout and rules. `make test && make smoke` must pass.

MIT licensed. The optional AI models are MIT and Apache-2.0.
