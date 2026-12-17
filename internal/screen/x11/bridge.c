//go:build linux && cgo

#include "bridge.h"

#include <X11/Xutil.h>
#include <X11/extensions/XTest.h>
#include <X11/extensions/Xinerama.h>
#include <sys/select.h>
#include <sys/time.h>
#include <stdlib.h>
#include <string.h>

Display *gg_x11_open(void) { return XOpenDisplay(NULL); }

int gg_x11_screen_geometry(Display *dpy, gg_x11_screen *out) {
	if (!dpy) return 0;
	int scr = DefaultScreen(dpy);
	out->x = 0;
	out->y = 0;
	out->width = DisplayWidth(dpy, scr);
	out->height = DisplayHeight(dpy, scr);
	return out->width > 0 && out->height > 0;
}

int gg_x11_monitors(Display *dpy, gg_x11_monitor *out, int cap) {
	int ev = 0, err = 0, n = 0;
	if (!dpy || cap <= 0 || !XineramaQueryExtension(dpy, &ev, &err) || !XineramaIsActive(dpy)) return 0;
	XineramaScreenInfo *si = XineramaQueryScreens(dpy, &n);
	if (!si) return 0;
	int filled = n < cap ? n : cap;
	for (int i = 0; i < filled; i++) {
		out[i].x = si[i].x_org;
		out[i].y = si[i].y_org;
		out[i].width = si[i].width;
		out[i].height = si[i].height;
	}
	XFree(si);
	return n;
}

int gg_x11_cursor(Display *dpy, int *x, int *y) {
	Window root = DefaultRootWindow(dpy);
	Window root_ret, child_ret;
	int rx, ry, wx, wy;
	unsigned int mask;
	if (!XQueryPointer(dpy, root, &root_ret, &child_ret, &rx, &ry, &wx, &wy, &mask)) return 0;
	*x = rx;
	*y = ry;
	return 1;
}

unsigned char *gg_x11_grab(Display *dpy, int x, int y, int w, int h, int *stride) {
	Window root = DefaultRootWindow(dpy);
	XImage *img = XGetImage(dpy, root, x, y, (unsigned int)w, (unsigned int)h, AllPlanes, ZPixmap);
	if (!img) return NULL;
	// Only the layout every modern server produces: depth 24 stored as 32 bpp
	// little-endian BGRX. Anything else is reported, not converted.
	if (img->bits_per_pixel != 32 || img->byte_order != LSBFirst) {
		XDestroyImage(img);
		return NULL;
	}
	size_t row = (size_t)w * 4;
	unsigned char *out = (unsigned char *)malloc(row * (size_t)h);
	if (!out) {
		XDestroyImage(img);
		return NULL;
	}
	for (int r = 0; r < h; r++) {
		memcpy(out + (size_t)r * row, img->data + (size_t)r * (size_t)img->bytes_per_line, row);
	}
	*stride = (int)row;
	XDestroyImage(img);
	return out;
}

unsigned int gg_x11_keycode(Display *dpy, const char *keysym_name) {
	KeySym ks = XStringToKeysym(keysym_name);
	if (ks == NoSymbol) return 0;
	return XKeysymToKeycode(dpy, ks);
}

void gg_x11_motion(Display *dpy, int x, int y) {
	XTestFakeMotionEvent(dpy, -1, x, y, CurrentTime);
	XSync(dpy, False);
}

void gg_x11_button(Display *dpy, int button, int down) {
	XTestFakeButtonEvent(dpy, button, down ? True : False, CurrentTime);
	XSync(dpy, False);
}

void gg_x11_key(Display *dpy, unsigned int keycode, int down) {
	XTestFakeKeyEvent(dpy, (KeyCode)keycode, down ? True : False, CurrentTime);
	XSync(dpy, False);
}

void gg_x11_sync(Display *dpy) { XSync(dpy, False); }

Window gg_x11_test_window(Display *dpy) {
	Window w = XCreateSimpleWindow(dpy, DefaultRootWindow(dpy), 50, 50, 300, 200, 0, 0, 0xFFFFFF);
	XSelectInput(dpy, w, KeyPressMask | KeyReleaseMask | ButtonPressMask | ButtonReleaseMask | PointerMotionMask | ExposureMask);
	XMapWindow(dpy, w);
	XSync(dpy, False);
	// No window manager under Xvfb: take the focus explicitly; with a WM
	// the late SetInputFocus after the map is usually honoured as well.
	XSetInputFocus(dpy, w, RevertToParent, CurrentTime);
	XSync(dpy, False);
	return w;
}

// pump drains the socket until a matching event shows up or the deadline passes.
static int pump(Display *dpy, int timeout_ms, int (*want)(XEvent *), XEvent *out) {
	struct timeval deadline, now;
	gettimeofday(&deadline, NULL);
	deadline.tv_usec += (long)timeout_ms * 1000;
	while (deadline.tv_usec >= 1000000) {
		deadline.tv_sec++;
		deadline.tv_usec -= 1000000;
	}
	for (;;) {
		while (XPending(dpy)) {
			XEvent ev;
			XNextEvent(dpy, &ev);
			if (want(&ev)) {
				*out = ev;
				return 1;
			}
		}
		gettimeofday(&now, NULL);
		long left_ms = (deadline.tv_sec - now.tv_sec) * 1000 + (deadline.tv_usec - now.tv_usec) / 1000;
		if (left_ms <= 0) return 0;
		fd_set fds;
		FD_ZERO(&fds);
		FD_SET(ConnectionNumber(dpy), &fds);
		struct timeval tv;
		tv.tv_sec = left_ms / 1000;
		tv.tv_usec = (left_ms % 1000) * 1000;
		if (select(ConnectionNumber(dpy) + 1, &fds, NULL, NULL, &tv) <= 0) return 0;
	}
}

static int want_key(XEvent *ev) { return ev->type == KeyPress; }
static int want_button(XEvent *ev) { return ev->type == ButtonPress; }

int gg_x11_wait_key(Display *dpy, int timeout_ms, unsigned int *keycode, unsigned long *keysym) {
	XEvent ev;
	if (!pump(dpy, timeout_ms, want_key, &ev)) return 0;
	*keycode = ev.xkey.keycode;
	// The character the key produced: the shifted level when Shift was held.
	*keysym = (unsigned long)XLookupKeysym(&ev.xkey, (ev.xkey.state & ShiftMask) ? 1 : 0);
	return 1;
}

int gg_x11_wait_button(Display *dpy, int timeout_ms, int *button, int *x, int *y) {
	XEvent ev;
	if (!pump(dpy, timeout_ms, want_button, &ev)) return 0;
	*button = ev.xbutton.button;
	*x = ev.xbutton.x_root;
	*y = ev.xbutton.y_root;
	return 1;
}

// gg_x11_shift_for reports whether a keysym sits on the shifted level of its
// keycode (uppercase letters, digits' symbols).
static int gg_x11_shift_for(Display *dpy, KeyCode kc, KeySym ks) {
	int per = 0;
	KeySym *m = XGetKeyboardMapping(dpy, kc, 1, &per);
	if (!m) return 0;
	int shift = per >= 2 && m[0] != ks && m[1] == ks;
	XFree(m);
	return shift;
}

int gg_x11_type_unicode(Display *dpy, const unsigned int *units, int n) {
	int min_code = 0, max_code = 0;
	XDisplayKeycodes(dpy, &min_code, &max_code);
	int per_code = 0;
	KeySym *map = XGetKeyboardMapping(dpy, min_code, max_code - min_code + 1, &per_code);
	if (!map || per_code <= 0) return -1;
	KeyCode spare = 0;
	for (int kc = min_code; kc <= max_code && !spare; kc++) {
		int bound = 0;
		for (int i = 0; i < per_code; i++) {
			if (map[(kc - min_code) * per_code + i] != NoSymbol) bound = 1;
		}
		if (!bound) spare = (KeyCode)kc;
	}
	XFree(map);
	if (!spare) return -1;
	KeyCode shift_code = XKeysymToKeycode(dpy, XK_Shift_L);
	int typed = 0;
	for (int i = 0; i < n; i++) {
		unsigned int cp = units[i];
		if (cp >= 0xD800 && cp <= 0xDBFF && i + 1 < n && units[i + 1] >= 0xDC00 && units[i + 1] <= 0xDFFF) {
			cp = 0x10000 + ((cp - 0xD800) << 10) + (units[i + 1] - 0xDC00);
			i++;
		}
		KeySym ks = cp <= 0xFF ? (KeySym)cp : (KeySym)cp | 0x01000000;
		// A character on the keyboard is typed on its own keycode, with
		// Shift when it sits on the shifted level. Only a character outside
		// the keymap borrows the spare keycode (the way xdotool does it):
		// remapping the spare keycode for every character made Firefox read
		// each letter through its stale XKB map and type CJK garbage (seen
		// live: 'Ada Lovelace' arrived as a row of U+646E while '7' was fine).
		KeyCode kc = XKeysymToKeycode(dpy, ks);
		int shift = 0;
		if (!kc) {
			XChangeKeyboardMapping(dpy, spare, 1, &ks, 1);
			XSync(dpy, False);
			kc = spare;
		} else {
			shift = gg_x11_shift_for(dpy, kc, ks);
		}
		if (shift && shift_code) XTestFakeKeyEvent(dpy, shift_code, True, CurrentTime);
		XTestFakeKeyEvent(dpy, kc, True, CurrentTime);
		XTestFakeKeyEvent(dpy, kc, False, CurrentTime);
		if (shift && shift_code) XTestFakeKeyEvent(dpy, shift_code, False, CurrentTime);
		XSync(dpy, False);
		typed++;
	}
	return typed;
}
