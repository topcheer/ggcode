# Live Stream

`internal/stream`, wired by `cmd/ggcode/tui2_open.go`

Streams the TUI transcript to RTMP/RTMPS platforms (YouTube, Twitch, Facebook, X, Bilibili, Douyin). In-process except the encoder: the transcript text is rendered to an image with the embedded font, encoded by an `ffmpeg` sub-process into FLV/H.264 with a silent AAC track, and published by one `ffmpeg` per target.

```
tui2 transcript snapshot (markdown, read off the UI thread; last good frame kept)  every 1/fps
  -> DirectRenderer (ANSI-aware layout, embedded DejaVu Sans Mono or font_path, 1280x720 default)  image.RGBA
  -> Encoder (one ffmpeg: libx264 -preset fast -tune stillimage, CBR 5 Mbps, GOP 2*fps, or a hardware
     encoder when `hardware_encoder` is set or detected; silent AAC)  -> FLV over a pipe
  -> fanOutBroadcaster -> one Target goroutine per enabled target (its own ffmpeg publishing url + key)
```

## Configuration (`StreamConfig`, `internal/stream/config.go`)

```yaml
stream:
  fps: 15              # default 15, capped at 60
  width: 1280          # 160..3840, even (yuv420p)
  height: 720          # 120..2160, even
  quality: 26          # x264 QP, 10..51
  font_size: 14
  # font_path: /path/to.ttf                 optional replacement for the embedded font
  # hardware_encoder: h264_videotoolbox     or h264_nvenc / h264_qsv / h264_vaapi
  targets:
    - name: youtube
      enabled: true
      url: "rtmps://a.rtmp.youtube.com/live2"
      key: "${YOUTUBE_STREAM_KEY}"
```

Keys expand `${ENV_VAR}` (`ExpandEnv`) and are masked in status output (`Target.maskURL` keeps `.../live2***`). Only `rtmp://` and `rtmps://` validate (`srt://` is rejected); name, url and key are required per target. `presets.go` lists the platform presets (id, ingest URL, help link); the key comes from the platform's live dashboard.

## Runtime

tui2 `/stream` opens the Live stream panel: `Manager.Status()` per target (state, masked url, last error, uptime, bytes sent) with start / stop (`OnStreamAction` -> `Manager.Start` / `Manager.Stop`). The frame source is a `ViewFunc` returning the transcript text and a nominal 100x40 terminal size; targets are configured in `ggcode.yaml` only (no runtime add / remove / toggle, no WebUI or IM endpoints).

## Components

| File | Role |
|---|---|
| `config.go` | `StreamConfig` / `StreamTarget`, defaults, validation |
| `direct_renderer.go`, `font.go`, `embedfonts/` | text -> `image.RGBA` |
| `encoder.go`, `hw_encoder.go` | the encoding ffmpeg (hardware encoders probed through `ffmpeg -encoders` under `encoderProbeTimeout`), silent AAC, FLV on stdout |
| `manager.go` | `frameLoop` (fps throttle), `fanOutBroadcaster`, `targetWriter`, `encoderExited` (an encoder that exits on its own is reaped idempotently) |
| `target.go` | `Target`: one publishing ffmpeg, states `idle / connecting / live / error / stopped` |
| `ffmpeg.go` | ffmpeg discovery and capability probes |
