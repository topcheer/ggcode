#ifndef GGCODE_SCREEN_MAC_BRIDGE_H
#define GGCODE_SCREEN_MAC_BRIDGE_H

#include <stdbool.h>
#include <stdint.h>

// Thin C surface over the Objective-C / CoreGraphics bridge implemented in
// bridge_darwin.m. Every function fails soft: capture and accessibility return NULL
// or 0 instead of raising.

typedef struct {
    uint32_t id;
    double x;
    double y;
    double width;
    double height;
    double scale;
} gg_display;

bool gg_screen_capture_allowed(void);
bool gg_request_screen_capture(void);
bool gg_accessibility_trusted(void);

// Fills out[0..max) with the active displays; returns the count.
int gg_displays(gg_display *out, int max);
uint32_t gg_main_display_id(void);

// kind: 0 move, 1 down, 2 up, 3 drag. button: 0 left, 1 right, 2 middle.
// flags carries the CGEventFlags of the held modifiers.
void gg_post_mouse(int kind, double x, double y, int button, int click_state, uint64_t flags);
void gg_post_key(uint16_t keycode, bool down, uint64_t flags);
void gg_post_unicode(const uint16_t *units, int len, uint64_t flags);
void gg_post_scroll(int32_t dy_lines, int32_t dx_lines, uint64_t flags);
bool gg_cursor_position(double *x, double *y);

// Captures one display into a malloc'd RGBA buffer (4 bytes per pixel, alpha
// 255). show_cursor < 0 keeps the backend default (ScreenCaptureKit draws the
// pointer), 0 excludes it, 1 includes it. backend: "auto" (ScreenCaptureKit),
// "sck" or "cg" (rejected: obsoleted in the macOS 15 SDK). Returns NULL on
// failure and sets *err (free with gg_free_string).
uint8_t *gg_capture_display(uint32_t display_id, int max_edge, int show_cursor, const char *backend,
                            int *out_w, int *out_h, int *out_stride, char **err);
void gg_free_buffer(void *p);

// Continuous capture (macOS 14+): one ScreenCaptureKit stream per display
// pushes frames already downscaled to max_edge as packed RGBA (stride = w*4)
// to the cgo-exported ggGoStreamFrame(ctx, rgba, w, h, stride, t, seq) on a
// private serial queue; the screen-control capture ring consumes them. The
// receiver must copy the pixels it needs: the buffer is freed when it
// returns. seq counts the frames of this stream from 1. gg_stream_start
// returns 0 on success and -1 on failure (sets *err). gg_stream_stop is
// idempotent and blocks until the stream has ended.
extern void ggGoStreamFrame(void *ctx, uint8_t *rgba, int w, int h, int stride, double t, int64_t seq);
int gg_stream_start(uint32_t display_id, int max_edge, double fps, int show_cursor, void *ctx, char **err);
void gg_stream_stop(uint32_t display_id);

// Frontmost app accessibility walk as JSON (free with gg_free_string).
char *gg_ax_tree(int max_depth, int max_nodes, int budget_ms, int child_cap);
char *gg_focused_app(void);
void gg_free_string(char *p);

// Accessibility walk with a retained snapshot: the snapshot keeps the live
// AXUIElement of every reported element (same index) plus the application
// element, so an action can address an element after the walk. pid 0 walks the
// frontmost app, pid > 0 that process (a background app). The JSON is freed
// with gg_free_string, the snapshot with gg_ax_snap_free. Action entry points
// return NULL on success and a malloc'd error string otherwise (gg_free_string).
char *gg_ax_tree_snap(int pid, int max_depth, int max_nodes, int budget_ms, int child_cap, uintptr_t *out_snap);
void gg_ax_snap_free(uintptr_t snap);
char *gg_ax_perform(uintptr_t snap, int idx, const char *action);
char *gg_ax_set_value(uintptr_t snap, int idx, const char *value);
char *gg_ax_insert_text(uintptr_t snap, int idx, const char *text);
char *gg_ax_set_focused(uintptr_t snap, int idx, int focused);
char *gg_ax_value(uintptr_t snap, int idx, char **err);
int gg_ax_focused_index(uintptr_t snap);
char *gg_ax_focused_insert_text(uintptr_t snap, const char *text);
char *gg_ax_focused_set_value(uintptr_t snap, const char *value);
// gg_find_pid resolves a running application by name, bundle id or numeric
// pid; 0 when nothing matches.
int gg_find_pid(const char *query);

// Captures one window of a process (RGBA, alpha 255) without raising it:
// ScreenCaptureKit renders an occluded window; a minimized one has no pixels.
// title and/or frame identify the window when a process has several. Returns
// NULL on failure and sets *err (free with gg_free_string). The frame the
// capture used (points, top-left origin) comes back through out_frame[4]
// (x, y, w, h) when it is not NULL.
uint8_t *gg_capture_window(int pid, const char *title, double x, double y, double w, double h, int max_edge, int show_cursor,
                           int *out_w, int *out_h, int *out_stride, double *out_frame, char **err);

#endif
