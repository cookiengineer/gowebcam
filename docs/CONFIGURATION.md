
# Manual Configuration

Non-interactive usage:

```sh
sudo webcamctl init --non-interactive \
  --device /dev/video0 \
  --width 1280 \
  --height 720 \
  --fps 30 \
  --recording-dir /opt/webcamd \
  --keep-local-days 7 \
  --free-space 1GB \
  --storage-host 192.168.0.30 \
  --storage-port 22 \
  --storage-user admin \
  --storage-password 'one-time-password' \
  --remote-dir /home/admin/Webcam_Backup \
  --wifi-enabled=false;
```

Use `--install-service=false` and `--start-service=false` to install it without
touching systemd services. Boolean flags follow Go's flag rules, so you have
to use `=false` rather than a separate word.

The service can be installed again later with `sudo webcamctl init` (it is
idempotent) or by writing a `/etc/systemd/system/webcamd.service` file manually.

### Example Configuration File

The file is located at `/etc/webcamd/webcamd.ini` (root, mode 0600).

```ini
[camera]
; 1920x1080 for 1080p
width        = 1280
height       = 720
device       = /dev/video0
fps          = 30
input_format = mjpeg
encoder      = auto
bitrate      = 4M

[recording]
directory       = /opt/webcamd
keep_local_days = 7
free_space      = 1GB
faststart       = true

[motion]
width             = 160
height            = 120
fps               = 5
threshold_percent = 1.5
cooldown_seconds  = 60
motion_for_frames = 2

[storage]
host              = 192.168.0.30
port              = 22
user              = admin
remote_dir        = /home/admin/Webcam_Backup
key_file          = /etc/webcamd/id_ed25519
known_hosts       = /etc/webcamd/known_hosts
state_file        = /var/lib/webcamd/state.json
verify            = size
retry_for_seconds = 300

[network]
enabled                    = false
interface                  = wlan1
ssid                       =
password                   =
connection                 =
check_host                 = 192.168.0.30
check_port                 = 22
reconnect_after_failures   = 3
reconnect_cooldown_seconds = 60
restart_networkmanager     = false

[logging]
level = info
```

Notes:

- `input_format = auto` probes the device with `v4l2-ctl` (ffmpeg) and prefers
  MJPEG, then H.264.
- `encoder = auto` uses `h264_v4l2m2m` for MJPEG input and stream copy for
  H.264 input. If the hardware encoder cannot be opened, the daemon falls back
  to `libx264`.
- 720p is the recommended default on a 1 GB Pi 4. 1080p works but uses roughly
  two CPU cores at 30 fps. The camera may drop to 24 fps in low light because
  of auto-exposure (this is expected).
- `restart_networkmanager` defaults to `false`. Enabling it can briefly affect
  the LAN interface. Leave it off unless you really need it with a flaky
  Wi-Fi connection.
- The Wi-Fi connection is given route metric 600, so the wired LAN (metric
  100) stays the preferred connection.
- The idle detector self-heals. It restarts ffmpeg if no frames arrive for
  10 seconds, if the raw gray frames are byte-identical for 60 seconds, or
  every 10 minutes.
- Motion detection uses a fixed pixel threshold of 25 and ignores the first
  3 seconds of each stream while the detector warms up.
- Recordings are split into fixed 60-second clips. A clip is kept only if the
  recording stream contains at least 2 seconds of continuous movement; clips
  without movement are deleted before validation and upload.
- `recording.free_space` accepts MB, GB and TB units case-insensitively, for
  example `1MB`, `2gb` or `1TB`.

The interactive `webcamctl init` configures Wi-Fi. To change the Wi-Fi
connection settings later:

```sh
sudo webcamctl wifi connect \
  --interface wlan1 \
  --ssid 'MyNet' \
  --password 'secret' \
  --save;

sudo webcamctl service restart;
```

The `--save` flag persists the interface, SSID, password and connection name
in the configuration. Without `--save` it is a one-off connectivity test.

## The webcamctl CLI command

```
webcamctl init [options]        provision directories, SSH key, storage and Wi-Fi
webcamctl show                  print configuration with secrets masked
webcamctl set section.key=value update one value (validated)
webcamctl doctor                installation and connectivity checks
webcamctl camera list|probe|test
webcamctl storage test          connect, write, verify and remove a remote file
webcamctl wifi status|scan|connect [--save]
webcamctl recordings list       local finalized recordings
webcamctl upload [--file NAME]  upload pending recordings
webcamctl service status|start|stop|restart|logs
webcamctl net check|recover     connectivity check and Wi-Fi recovery
webcamctl version
```

Most commands read the `/etc/webcamd/webcamd.ini` and therefore need to be run with `sudo`.

## Upload Workflow and Idempotency

1. A finalized MP4 is added to `/var/lib/webcamd/state.json`.
2. The uploader connects with the pinned host key and the ed25519 key.
3. It writes `<name>.mp4.part` on the server, closes it, then  renames it to
   `<name>.mp4` and verifies the remote size.
4. On startup and every 5 minutes, the remote directory is listed.
   A local file whose remote counterpart is missing or has a different size is
   queued again. A matching remote file marks the local entry uploaded.
5. Uploaded local copies are deleted after `keep_local_days` (`0` keeps them
   until disk cleanup is needed), or earlier when free disk space drops below
   `recording.free_space`. Unconfirmed files are never deleted.
6. On startup, any segments left in `.inprogress` by a crash are validated and
   promoted if possible. A truncated current MP4 is moved to `.corrupt`
   instead of being uploaded as a broken file.

A clean shutdown (`systemctl stop webcamd`) finalizes the current segment and
attempts a final upload for up to around 25 seconds (depending on encoder performance).
Anything still pending is picked up on the next start.

## Systemd Integration

The systemd service is installed with the `webcamctl init` command:

```ini
[Unit]
Description=gowebcam motion recording daemon
After=network.target
Wants=network.target

[Service]
Type=simple
ExecStart=/usr/local/bin/webcamd -config /etc/webcamd/webcamd.ini
Restart=always
RestartSec=5
TimeoutStopSec=120
KillSignal=SIGTERM
KillMode=mixed

[Install]
WantedBy=multi-user.target
```

The `KillMode=mixed` setting is important:

It ensures systemd signals only the daemon, so the daemon can send `SIGINT` to
ffmpeg and let it write the MP4 trailer. With the default `control-group`, ffmpeg
is terminated directly and the last file can be truncated.

SystemD Logs:

```sh
sudo webcamctl service logs;
sudo journalctl -u webcamd -f;
```
