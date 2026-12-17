//go:build linux && cgo

// X11 bridge for the in-process screen backend (Linux, cgo). Plain Xlib
// plus XTEST: XGetImage for capture, XTestFake* for input.
#ifndef GG_X11_BRIDGE_H
#define GG_X11_BRIDGE_H

#include <X11/Xlib.h>

typedef struct {
	int x, y, width, height;
} gg_x11_screen;

// gg_x11_open connects to $DISPLAY (NULL when refused or unset).
Display *gg_x11_open(void);

// gg_x11_screen_geometry fills the default screen's size; returns 0 on error.
int gg_x11_screen_geometry(Display *dpy, gg_x11_screen *out);

// gg_x11_monitors fills out[0..cap) with the Xinerama layout (which the X
// server derives from RandR monitors) in root coordinates and returns the
// monitor count, or 0 when the server reports no layout (single screen).
typedef struct {
	int x, y, width, height;
} gg_x11_monitor;

int gg_x11_monitors(Display *dpy, gg_x11_monitor *out, int cap);

// gg_x11_cursor reads the pointer position in root coordinates.
int gg_x11_cursor(Display *dpy, int *x, int *y);

// gg_x11_grab copies a root-window rectangle as top-down 32-bit BGRX rows
// into a malloc'd buffer (stride in *stride); NULL when the image is not a
// 32-bpp little-endian ZPixmap. Caller frees.
unsigned char *gg_x11_grab(Display *dpy, int x, int y, int w, int h, int *stride);

// gg_x11_keycode maps an X keysym name ("a", "Return", "Super_L", ...) to a
// keycode; 0 when nothing is bound.
unsigned int gg_x11_keycode(Display *dpy, const char *keysym_name);

// Input posting through XTEST, followed by a sync so the server has applied
// it when the call returns.
void gg_x11_motion(Display *dpy, int x, int y);
void gg_x11_button(Display *dpy, int button, int down);
void gg_x11_key(Display *dpy, unsigned int keycode, int down);
void gg_x11_sync(Display *dpy);

// gg_x11_type_unicode types UTF-16 units (as 32-bit words): a character on
// the keyboard goes through its own keycode (Shift when on the shifted
// level), anything else through a spare keycode remapped to its keysym.
// Returns the number of characters typed or -1.
int gg_x11_type_unicode(Display *dpy, const unsigned int *units, int n);

// Test helpers: a mapped, focused window that records input events, so a
// test can prove XTEST events reached the server and the focus target.
Window gg_x11_test_window(Display *dpy);
// gg_x11_wait_key blocks up to timeout_ms for a KeyPress on the test window
// and reports its keycode and keysym (with the mapping in force). Returns 1 on
// success, 0 on timeout.
int gg_x11_wait_key(Display *dpy, int timeout_ms, unsigned int *keycode, unsigned long *keysym);
// gg_x11_wait_button blocks up to timeout_ms for a ButtonPress on the test
// window and reports button and root coordinates.
int gg_x11_wait_button(Display *dpy, int timeout_ms, int *button, int *x, int *y);

#endif
