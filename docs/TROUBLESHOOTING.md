
# Testing

The repository has unit tests for configuration parsing, motion detection,
camera argument construction, uploader state/retention and network error
classification:

```sh
make test;
make vet;
```

On the Raspberry Pi, useful end-to-end tests:

```sh
sudo webcamctl doctor;
sudo webcamctl camera test;
sudo webcamctl storage test;
sudo webcamctl recordings list;

ls -lh /home/$USER/Webcam_Backup;
```

Motion detection can be simulated without touching the scene by changing a
camera control repeatedly while the idle detector runs (the repeated changes
also cover the recording detector's initial 3-second warmup):

```sh
for i in 1 2 3 4 5 6 7 8; do
  sudo v4l2-ctl -d /dev/video0 --set-ctrl=brightness=255;
  sleep 1;
  sudo v4l2-ctl -d /dev/video0 --set-ctrl=brightness=128;
  sleep 1;
done
```

A recording should start, retain a clip containing at least 2 seconds of
continuous movement, stop after the cooldown, and appear on the server.

# Troubleshooting

- **`Device or resource busy`**: another process (often a running webcamd)
  owns the camera. Only one ffmpeg process may open the C920 at a time.
- **Hardware encoder errors**: check `ffmpeg -hide_banner -encoders | grep
  v4l2m2m` and `v4l2-ctl -d /dev/video11 --info`. The daemon falls back to
  `libx264` if the encoder test fails.
- **No motion recordings**: lower `motion.threshold_percent`, check the
  `motion detected` log lines, and remember the first 3 seconds are ignored
  while the detector warms up. If the service is active but the camera stream
  has gone stale, the idle watchdog restarts it automatically;
  `sudo systemctl restart webcamd` forces this immediately.
- **Uploads not happening**: run `sudo webcamctl storage test` and inspect
  `journalctl -u webcamd`. The state file records the last error and retry
  time.
- **Wrong filenames after boot**: the Pi has no RTC. Ensure NTP is active
  (`timedatectl`) before relying on timestamps.
- **Wi-Fi**: `nmcli device status`, `nmcli device wifi list ifname wlan1`.
  The USB RTL88x2BU can log `rtw88` USB register warnings; the onboard
  `wlan0` works as a fallback by changing `network.interface` and re-running
  `webcamctl init`.
