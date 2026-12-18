# gowebcam

A small, dependency-light webcam recorder for Raspberry Pi. It watches a V4L2
camera, records H.264 MP4 segments when motion is detected, and uploads them to
an SSH/SFTP storage server. Failed or missing uploads are retried idempotently.

Tested on a Raspberry Pi 4B (1 GB) with a Logitech C920 on Debian 13 (trixie),
using the Pi's hardware H.264 encoder.

### Features

- Idle motion detection at low resolution, recording only while something moves
- H.264 recording via the Pi hardware encoder (`h264_v4l2m2m`), with fallbacks
- 60-second clips; clips without at least 2 seconds of continuous movement are
  deleted before upload
- Filenames in `YYYY-MM-DD_HH-MM-SS.mp4` format (local time)
- SSH/SFTP upload with atomic `.part` filename renames, and size and state verification
- Remote files are checked against local state on startup and periodically, so missing recordings are re-uploaded
- Network recovery via `nmcli` for the Wi-Fi interface only. The LAN interface
  and its default route are left alone (Wi-Fi gets route metric 600)
- `webcamctl init` configures directories, SSH keys, storage access and Wi-Fi configuration
- Single static Go binary (`CGO_ENABLED=0`), no runtime dependencies except
  `ffmpeg`/`ffprobe`, `v4l2-ctl`, `nmcli` and `systemctl`.

### Workflow

```
 idle:     ffmpeg -> 160x120 gray @5fps -> Go motion detector
 motion:   ffmpeg
           -> H.264 MP4 segments + 160x120 gray pipe
           -> finalized files in /opt/webcamd
           -> uploader via SSH connection -> storage server
```

While idle, ffmpeg only decodes a tiny grayscale stream.

On motion detection, the idle process is stopped and a recording process
starts. It writes MP4 segments and simultaneously emits the grayscale stream
used for continued motion detection.

A session ends after the `motion.cooldown_seconds` option without motion.
Recordings roll over every 60 seconds. A clip is kept only when the recording
stream contains at least 2 seconds of continuous movement; clips without
movement (false triggers and cooldown tails) are deleted before upload.

Completed files are validated with `ffprobe`, optionally remuxed with
`+faststart` if configured, and then moved into the recording directory
and queued for upload.

### Requirements

On the Raspberry Pi running Debian/Raspbian:

```sh
sudo apt install ffmpeg v4l-utils network-manager openssh-server;
```

The webcamd service runs as root (needs camera access, `nmcli` control, and system path access).
`ffmpeg` 7.x on Debian 13 provides `h264_v4l2m2m` for the Pi hardware encoder.

### Building

For building, Go 1.27+ is enough; no CGO is used.

```sh
cd /path/to/gowebcam;

make build;          # host binaries in bin/
make build-arm64;    # static linux/arm64 binaries in bin/linux-arm64/
make install-remote admin@webcam:22;  # build, copy over SSH and restart webcamd
make test;
make vet;
```

All builds set `CGO_ENABLED=0`. The `make install` command installs `webcamd`
and `webcamctl` into `/usr/local/bin`.

### Installation (on the Raspberry Pi)

```sh
cd /path/to/gowebcam;

make build-arm64;

# copy the arm64 binaries
scp bin/linux-arm64/webcamd bin/linux-arm64/webcamctl admin@webcam:/tmp/

# On the Raspberry Pi
ssh admin@webcam;

# install binaries
sudo install -m 0755 /tmp/webcamd /usr/local/bin/webcamd;
sudo install -m 0755 /tmp/webcamctl /usr/local/bin/webcamctl;

# configuration: directories, SSH key/auth, storage server, optional Wi-Fi, systemd unit
sudo webcamctl init;
```

### Automated Configuration

The `webcamctl init` command is interactive. It asks for the camera source stream,
video resolution, storage server, SSH credentials (used once to install the public key)
and Wi-Fi credentials.

It also writes `/etc/webcamd/webcamd.ini` with mode 0600, creates the local storage
folder `/opt/webcamd`, generates the `/etc/webcamd/id_ed25519` SSH key, pins the
server host key in `/etc/webcamd/known_hosts`, creates the remote backup directory
and starts the `webcamd.service`.

The TL;DR is that `webcamctl init` automates the installation process.

### Manual Configuration

Manual Configuration is documented in the [CONFIGURATION.md](docs/CONFIGURATION.md),
but it is heavily recommended to use the automated `webcamctl init` workflow on
the Raspberry Pi via SSH. This way it is guaranteed that the settings work, because
that workflow also runs the doctor checks for camera capture and storage access.

### Troubleshooting

There's a separate [TROUBLESHOOTING.md](docs/TROUBLESHOOTING.md) with
Testing and Troubleshooting instructions, which documents the common
pitfalls.

### License

This project is released under AGPL-3.0-only license.
The AGPL3 license text is available in [LICENSE.txt](./LICENSE.txt).

