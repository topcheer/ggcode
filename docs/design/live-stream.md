# Live Stream

`internal/stream`, wired by `cmd/ggcode/tui2_open.go`

## Overview

Built-in live streaming of the TUI transcript to RTMP/RTMPS platforms (YouTube, Twitch, Facebook, X, Bilibili, Douyin). Everything happens in-process except the encoder: the terminal text is rendered to an image with the embedded font, encoded by an `ffmpeg` sub-process into an FLV/H.264 stream with a silent AAC track, and published by one `ffmpeg` per configured target.

```
tui2 transcript snapshot (markdown, off the UI thread; last good frame kept)
        │ every 1/fps (default 15)
        ▼
DirectRenderer (ANSI-aware text layout, embedded DejaVu Sans Mono, 1280x720 default)
        │ image.RGBA
        ▼
Encoder (one ffmpeg: libx264 -preset fast -tune stillimage, or a hardware encoder
         when `hardware_encoder` is set or detected) -> FLV over a pipe
        │
        ▼ fanOutBroadcaster -> one Target goroutine per enabled target
Target (its own ffmpeg reading the FLV, publishing to url + key over RTMP/RTMPS)
```

## Configuration (`StreamConfig`, `internal/stream/config.go`)

```yaml
stream:
  fps: 15              # default 15, capped at 60
  width: 1280          # default 1280; 160..3840, even (yuv420p)
  height: 720          # default 720; 120..2160, even
  quality: 26          # x264 QP, 10..51
  font_size: 14
  # font_path: /path/to.ttf        optional replacement for the embedded font
  # hardware_encoder: h264_videotoolbox   or h264_nvenc / h264_qsv / h264_vaapi
  targets:
    - name: youtube
      enabled: true
      url: "rtmps://a.rtmp.youtube.com/live2"
      key: "${YOUTUBE_STREAM_KEY}"
    - name: bilibili
      enabled: true
      url: "rtmp://live-push.bilivideo.com/live-bvc"
      key: "${BILIBILI_STREAM_KEY}"
```

- Keys support `${ENV_VAR}` expansion and are never logged. Only `rtmp://` and `rtmps://` target URLs validate (`srt://` is rejected as unsupported); name, url and key are required per target.
- `presets.go` carries the platform presets (id, name, ingest URL, help link) used by the UI that helps set a target up; the stream key always comes from the platform's live dashboard.

## Runtime control

- tui2 `/stream` opens the Live stream panel: status per target (`Manager.Status()`: state, url, last error, uptime, bytes sent) with start / stop actions (`OnStreamAction` -> `Manager.Start` / `Manager.Stop`). Targets are configured in `ggcode.yaml`; there is no runtime add/remove/toggle.
- The frame source is a `ViewFunc` returning the current transcript text and a nominal terminal size (100x40); the frame loop calls it off the UI thread and keeps the last non-empty snapshot when the UI thread does not answer in time.

## Components

| File | Role |
|---|---|
| `config.go` | `StreamConfig` / `StreamTarget`, defaults, validation |
| `presets.go` | platform presets |
| `direct_renderer.go`, `font.go`, `embedfonts/` | text -> `image.RGBA` (ANSI parsing, embedded DejaVu Sans Mono, optional TTF) |
| `encoder.go`, `hw_encoder.go` | the encoding `ffmpeg` (libx264 `-tune stillimage` CBR 5 Mbps, GOP 2*fps; hardware encoders probed through `ffmpeg -encoders` under `encoderProbeTimeout`), silent AAC audio (platforms such as YouTube require an audio track), FLV on stdout |
| `manager.go` | `Manager`: `frameLoop` (fps throttle, capture + encode), `fanOutBroadcaster`, `targetWriter`, `encoderExited` bookkeeping |
| `target.go` | `Target`: one publishing `ffmpeg` per target, states `idle / connecting / live / error / stopped`, bytes sent and uptime |
| `ffmpeg.go` | ffmpeg binary discovery and capability probes |

A target whose publisher exits is reported in `error` state with the last error; `Manager.Stop()` stops the targets and the encoder, and an encoder that exits on its own is reaped idempotently (`encoderExited`).

## Related

- `cmd/ggcode/tui2_open.go` - `/stream` panel wiring, `OnStreamAction`
- `internal/config/config.go` - the `stream:` section
