// Objective-C bridge for the macOS screen-control backend.
//
// Compiled only with cgo on darwin (bridge.go imports "C"); the package's
// !cgo stub keeps CGO_ENABLED=0 cross-builds working. All functions fail soft.

#import <Foundation/Foundation.h>
#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <CoreGraphics/CoreGraphics.h>
#import <QuartzCore/QuartzCore.h>

#include <os/lock.h>
#include <stdlib.h>
#include <string.h>

#import "bridge.h"

#if __has_include(<ScreenCaptureKit/ScreenCaptureKit.h>)
#import <ScreenCaptureKit/ScreenCaptureKit.h>
#define GG_HAVE_SCK 1
#else
#define GG_HAVE_SCK 0
#endif

static void gg_set_err(char **err, NSString *msg) {
    if (!err) return;
    const char *s = [msg UTF8String];
    *err = strdup(s ? s : "unknown error");
}

// gg_handoff is the +1 result slot between a completion block and the thread
// waiting on it. The waiter may time out before the block runs, or the block
// may run between the waiter's timeout and its abandon() - in both cases the
// block's result is released by whichever side observes the abandonment, so a
// late completion leaks nothing. Both sides hold a reference; the last one
// frees the slot.
typedef struct gg_handoff {
    os_unfair_lock lock;
    void *slot;                       // the +1 reference the block hands over
    void (*release)(void *);          // drops a reference nobody took
    BOOL abandoned;                   // the waiter timed out and is gone
    int refs;                         // waiter + block
} gg_handoff;

// gg_handoff_new returns NULL only under allocation failure.
static gg_handoff *gg_handoff_new(void (*release)(void *)) {
    gg_handoff *h = calloc(1, sizeof(*h));
    if (!h) return NULL;
    h->release = release;
    h->refs = 2;
    return h;
}

static void gg_handoff_release(gg_handoff *h) {
    os_unfair_lock_lock(&h->lock);
    int left = --h->refs;
    os_unfair_lock_unlock(&h->lock);
    if (left == 0) free(h);
}

// The waiter timed out. A result the block stored in the window between the
// timeout and this call has no taker any more: release it here.
static void gg_handoff_abandon(gg_handoff *h) {
    void *orphan = NULL;
    os_unfair_lock_lock(&h->lock);
    h->abandoned = YES;
    orphan = h->slot;
    h->slot = NULL;
    os_unfair_lock_unlock(&h->lock);
    if (orphan) h->release(orphan);
    gg_handoff_release(h);
}

// Allocation failed before the completion block could be scheduled: no block
// will ever drop the second reference, so both are released here. abandon
// alone leaves the struct alive (the leak the #6162 follow-up review noted).
static void gg_handoff_discard(gg_handoff *h) {
    gg_handoff_abandon(h);
    gg_handoff_release(h);
}

// The block stores its +1 result, or releases it when the waiter is gone, and
// drops its own reference.
static void gg_handoff_store(gg_handoff *h, void *result) {
    BOOL abandoned = NO;
    os_unfair_lock_lock(&h->lock);
    abandoned = h->abandoned;
    if (!abandoned) h->slot = result;
    os_unfair_lock_unlock(&h->lock);
    if (abandoned && result) h->release(result);
    gg_handoff_release(h);
}

// The waiter takes the +1 result once the semaphore fired.
static void *gg_handoff_take(gg_handoff *h) {
    os_unfair_lock_lock(&h->lock);
    void *p = h->slot;
    h->slot = NULL;
    os_unfair_lock_unlock(&h->lock);
    gg_handoff_release(h);
    return p;
}

static void gg_release_nsobject(void *p) { [(id)p release]; }
static void gg_release_cgimage(void *p) { CGImageRelease((CGImageRef)p); }

bool gg_screen_capture_allowed(void) {
    if (@available(macOS 10.15, *)) {
        return CGPreflightScreenCaptureAccess();
    }
    return true;
}

bool gg_request_screen_capture(void) {
    if (@available(macOS 10.15, *)) {
        return CGRequestScreenCaptureAccess();
    }
    return true;
}

bool gg_accessibility_trusted(void) { return AXIsProcessTrusted(); }

int gg_displays(gg_display *out, int max) {
    if (!out || max <= 0) return 0;
    CGDirectDisplayID ids[32];
    uint32_t count = 0;
    if (CGGetActiveDisplayList(32, ids, &count) != kCGErrorSuccess) return 0;
    int n = 0;
    for (uint32_t i = 0; i < count && n < max; i++) {
        CGRect b = CGDisplayBounds(ids[i]);
        double scale = 1.0;
        CGDisplayModeRef mode = CGDisplayCopyDisplayMode(ids[i]);
        if (mode) {
            size_t pw = CGDisplayModeGetPixelWidth(mode);
            size_t w = CGDisplayModeGetWidth(mode);
            if (w > 0 && pw > 0) scale = (double)pw / (double)w;
            CGDisplayModeRelease(mode);
        }
        out[n].id = ids[i];
        out[n].x = b.origin.x;
        out[n].y = b.origin.y;
        out[n].width = b.size.width;
        out[n].height = b.size.height;
        out[n].scale = scale;
        n++;
    }
    return n;
}

uint32_t gg_main_display_id(void) { return (uint32_t)CGMainDisplayID(); }

void gg_post_mouse(int kind, double x, double y, int button, int click_state, uint64_t flags) {
    CGMouseButton mb = kCGMouseButtonLeft;
    if (button == 1) {
        mb = kCGMouseButtonRight;
    } else if (button == 2) {
        mb = kCGMouseButtonCenter;
    }
    CGEventType type = kCGEventMouseMoved;
    switch (kind) {
        case 1:
            type = (mb == kCGMouseButtonLeft) ? kCGEventLeftMouseDown
                 : (mb == kCGMouseButtonRight) ? kCGEventRightMouseDown
                 : kCGEventOtherMouseDown;
            break;
        case 2:
            type = (mb == kCGMouseButtonLeft) ? kCGEventLeftMouseUp
                 : (mb == kCGMouseButtonRight) ? kCGEventRightMouseUp
                 : kCGEventOtherMouseUp;
            break;
        case 3:
            type = (mb == kCGMouseButtonLeft) ? kCGEventLeftMouseDragged
                 : (mb == kCGMouseButtonRight) ? kCGEventRightMouseDragged
                 : kCGEventOtherMouseDragged;
            break;
        default:
            type = kCGEventMouseMoved;
            break;
    }
    CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
    CGEventRef ev = CGEventCreateMouseEvent(src, type, CGPointMake(x, y), mb);
    if (ev) {
        if (click_state > 0) {
            CGEventSetIntegerValueField(ev, kCGMouseEventClickState, click_state);
        }
        CGEventSetFlags(ev, (CGEventFlags)flags);
        CGEventPost(kCGHIDEventTap, ev);
        CFRelease(ev);
    }
    if (src) CFRelease(src);
}

void gg_post_key(uint16_t keycode, bool down, uint64_t flags) {
    CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
    CGEventRef ev = CGEventCreateKeyboardEvent(src, (CGKeyCode)keycode, down);
    if (ev) {
        CGEventSetFlags(ev, (CGEventFlags)flags);
        CGEventPost(kCGHIDEventTap, ev);
        CFRelease(ev);
    }
    if (src) CFRelease(src);
}

void gg_post_unicode(const uint16_t *units, int len, uint64_t flags) {
    if (!units || len <= 0) return;
    CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
    for (int i = 0; i < 2; i++) {
        CGEventRef ev = CGEventCreateKeyboardEvent(src, 0, i == 0);
        if (!ev) continue;
        CGEventKeyboardSetUnicodeString(ev, (UniCharCount)len, (const UniChar *)units);
        CGEventSetFlags(ev, (CGEventFlags)flags);
        CGEventPost(kCGHIDEventTap, ev);
        CFRelease(ev);
    }
    if (src) CFRelease(src);
}

void gg_post_scroll(int32_t dy_lines, int32_t dx_lines, uint64_t flags) {
    CGEventSourceRef src = CGEventSourceCreate(kCGEventSourceStateHIDSystemState);
    CGEventRef ev = CGEventCreateScrollWheelEvent(src, kCGScrollEventUnitLine, 2, dy_lines, dx_lines);
    if (ev) {
        CGEventSetFlags(ev, (CGEventFlags)flags);
        CGEventPost(kCGHIDEventTap, ev);
        CFRelease(ev);
    }
    if (src) CFRelease(src);
}

bool gg_cursor_position(double *x, double *y) {
    CGEventRef ev = CGEventCreate(NULL);
    if (!ev) return false;
    CGPoint p = CGEventGetLocation(ev);
    CFRelease(ev);
    if (x) *x = p.x;
    if (y) *y = p.y;
    return true;
}

// --- capture ---------------------------------------------------------------

static void gg_fit(int pw, int ph, int max_edge, int *tw, int *th) {
    int w = pw, h = ph;
    if (max_edge > 0) {
        int longest = w > h ? w : h;
        if (longest > max_edge) {
            double s = (double)max_edge / (double)longest;
            w = (int)llround((double)w * s);
            h = (int)llround((double)h * s);
            if (w < 1) w = 1;
            if (h < 1) h = 1;
        }
    }
    *tw = w;
    *th = h;
}

// gg_image_to_rgba draws img scaled into an RGBA8 context (alpha 255, so a
// Go image.NRGBA over the buffer encodes and luma-samples exactly).
static uint8_t *gg_image_to_rgba(CGImageRef img, int tw, int th, int *out_w, int *out_h, int *out_stride) {
    if (!img || tw <= 0 || th <= 0) return NULL;
    size_t stride = (size_t)tw * 4;
    uint8_t *buf = (uint8_t *)malloc(stride * (size_t)th);
    if (!buf) return NULL;
    CGColorSpaceRef cs = CGColorSpaceCreateWithName(kCGColorSpaceSRGB);
    CGContextRef ctx = CGBitmapContextCreate(buf, (size_t)tw, (size_t)th, 8, stride, cs,
                                             kCGImageAlphaPremultipliedLast | kCGBitmapByteOrder32Big);
    CGColorSpaceRelease(cs);
    if (!ctx) {
        free(buf);
        return NULL;
    }
    CGContextSetInterpolationQuality(ctx, kCGInterpolationMedium);
    CGContextDrawImage(ctx, CGRectMake(0, 0, (CGFloat)tw, (CGFloat)th), img);
    CGContextRelease(ctx);
    *out_w = tw;
    *out_h = th;
    *out_stride = (int)stride;
    return buf;
}

#if GG_HAVE_SCK
static SCShareableContent *gg_content_cache = nil;
static double gg_content_time = 0;
// gg_content_refreshed is when the last forced refresh ran. A capture for a
// display the content does not list refreshes once and retries; a caller that
// keeps asking for such a display (locked screen, display gone) would otherwise
// rebuild the content graph on every grab, so a second refresh waits
// gg_content_refresh_min.
static double gg_content_refreshed = 0;
static const double gg_content_refresh_min = 1.0;

static NSLock *gg_lock(void) {
    static NSLock *l = nil;
    if (!l) l = [[NSLock alloc] init];
    return l;
}

// gg_shareable_content returns the cached SCShareableContent, fetching it when
// there is none or the 10 s TTL expired. SCShareableContent is the expensive
// part of a one-shot grab (~50-100 ms); caching keeps a 4 fps capture loop
// responsive. The caller must release the returned object.
static SCShareableContent *gg_shareable_content(double timeout_s, bool refresh) {
    NSLock *lock = gg_lock();
    [lock lock];
    double now = CACurrentMediaTime();
    if (gg_content_cache && (!refresh || now - gg_content_refreshed < gg_content_refresh_min) &&
        now - gg_content_time < 10.0) {
        SCShareableContent *cached = [gg_content_cache retain];
        [lock unlock];
        return cached;
    }
    gg_content_refreshed = now;
    @autoreleasepool {
        gg_handoff *h = gg_handoff_new(gg_release_nsobject);
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        if (!h || !sem) { // allocation failure: fail the fetch, never block without a slot
            if (h) gg_handoff_discard(h);
            [lock unlock];
            return nil;
        }
        dispatch_retain(sem); // the completion block's reference; it may run after the timeout below
        [SCShareableContent getShareableContentWithCompletionHandler:^(SCShareableContent *c, NSError *e) {
            gg_handoff_store(h, c ? [c retain] : NULL);
            dispatch_semaphore_signal(sem);
            dispatch_release(sem);
        }];
        if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(timeout_s * NSEC_PER_SEC))) != 0) {
            gg_handoff_abandon(h);
            [lock unlock];
            dispatch_release(sem);
            return nil;
        }
        dispatch_release(sem);
        SCShareableContent *content = gg_handoff_take(h);
        if (content) {
            [gg_content_cache release];
            gg_content_cache = [content retain];
            gg_content_time = CACurrentMediaTime();
        }
        [lock unlock];
        return content;
    }
}

// One-shot ScreenCaptureKit grab (macOS 14+). SCK downscales in the compositor
// and shows the cursor unless show_cursor is false; the bridge holds no
// long-lived stream in v1.
//
// Every entry point that touches Foundation/AppKit/ScreenCaptureKit runs inside
// an @autoreleasepool: the bridge is called from cgo goroutines whose threads
// have no autorelease pool, so without one every autoreleased object the
// frameworks produce (the NSError and copied completion block of each failed
// capture, shareable-content dictionaries, ...) lives until process exit. Long
// desktop sessions accumulated tens of millions of 48/64-byte nodes (several
// GB) that way, invisible to Go's heap profile.
static CGImageRef gg_capture_sck(uint32_t display_id, int tw, int th, double timeout_s, int show_cursor) {
    if (@available(macOS 14.0, *)) {
        for (int attempt = 0; attempt < 2; attempt++) {
            SCShareableContent *content = gg_shareable_content(timeout_s, attempt > 0);
            if (!content) return NULL;
            SCDisplay *target = nil;
            for (SCDisplay *d in content.displays) {
                if (d.displayID == display_id) {
                    target = d;
                    break;
                }
            }
            if (!target) {
                [content release];
                continue; // stale cache: refresh once and retry
            }
            CGImageRef shot = NULL;
            @autoreleasepool {
                SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:target excludingWindows:@[]];
                SCStreamConfiguration *cfg = [[SCStreamConfiguration alloc] init];
                cfg.width = (size_t)tw;
                cfg.height = (size_t)th;
                cfg.showsCursor = show_cursor ? YES : NO;
                cfg.scalesToFit = YES;
                gg_handoff *h = gg_handoff_new(gg_release_cgimage);
                dispatch_semaphore_t sem = dispatch_semaphore_create(0);
                if (h && sem) { // either NULL only under allocation failure: the grab just fails
                    dispatch_retain(sem); // the completion block's reference; it may run after the timeout
                    [SCScreenshotManager captureImageWithFilter:filter
                                                  configuration:cfg
                                              completionHandler:^(CGImageRef img, NSError *err) {
                                                  gg_handoff_store(h, img ? CGImageRetain(img) : NULL);
                                                  dispatch_semaphore_signal(sem);
                                                  dispatch_release(sem);
                                              }];
                    if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(timeout_s * NSEC_PER_SEC))) != 0) {
                        gg_handoff_abandon(h);
                    } else {
                        shot = gg_handoff_take(h); // the image outlives the pool: the caller releases it
                    }
                    dispatch_release(sem);
                } else if (h) {
                    gg_handoff_discard(h); // no block was scheduled: drop both references
                }
                [filter release];
                [cfg release];
            }
            [content release];
            if (shot) return shot;
            // Failed with possibly stale content: retry once with a refresh.
        }
    }
    return NULL;
}

// gg_find_window picks the SCWindow of a process: by title when given, else
// the largest (the main window). An occluded window still has pixels; a
// minimized one does not and the capture below fails for it.
static SCWindow *gg_find_window(SCShareableContent *content, int pid, const char *title, double x, double y, double w, double h) {
    SCWindow *best = nil;
    double best_area = -1;
    NSString *want = title && *title ? [NSString stringWithUTF8String:title] : nil;
    for (SCWindow *win in content.windows) {
        if (win.owningApplication.processID != pid) continue;
        CGRect f = win.frame;
        double area = f.size.width * f.size.height;
        if (want.length) {
            // Title first; a title-less or renamed window falls back to the
            // frame the accessibility walk reported.
            if ([win.title isEqualToString:want]) return win;
            if (fabs(f.origin.x - x) <= 2 && fabs(f.origin.y - y) <= 2 && fabs(f.size.width - w) <= 2 && fabs(f.size.height - h) <= 2) return win;
            continue;
        }
        if (area > best_area) {
            best = win;
            best_area = area;
        }
    }
    return best;
}

// gg_capture_window_sck captures one window of a process through
// ScreenCaptureKit (macOS 14+): the compositor renders the window even when
// other windows cover it, and nothing is raised or focused to do so.
static CGImageRef gg_capture_window_sck(int pid, const char *title, double x, double y, double w, double h,
                                        int tw, int th, double timeout_s, int show_cursor, char **err) {
    if (@available(macOS 14.0, *)) {
        for (int attempt = 0; attempt < 2; attempt++) {
            SCShareableContent *content = gg_shareable_content(timeout_s, attempt > 0);
            if (!content) {
                if (err) *err = strdup("screen/mac: no shareable content (is Screen Recording granted?)");
                return NULL;
            }
            SCWindow *win = gg_find_window(content, pid, title, x, y, w, h);
            if (!win) {
                [content release];
                if (attempt == 0) continue; // stale cache: refresh once and retry
                if (err) *err = strdup("screen/mac: the window was not found (closed or minimized: a minimized window has no pixels)");
                return NULL;
            }
            SCContentFilter *filter = [[SCContentFilter alloc] initWithDesktopIndependentWindow:win];
            SCStreamConfiguration *cfg = [[SCStreamConfiguration alloc] init];
            cfg.width = (size_t)tw;
            cfg.height = (size_t)th;
            cfg.showsCursor = show_cursor ? YES : NO;
            cfg.scalesToFit = YES;
            cfg.ignoreShadowsSingleWindow = YES; // the branch is already gated on macOS 14
            gg_handoff *h = gg_handoff_new(gg_release_cgimage);
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            CGImageRef taken = NULL;
            if (h && sem) { // either NULL only under allocation failure: the grab just fails
                dispatch_retain(sem); // the completion block's reference; it may run after the timeout
                [SCScreenshotManager captureImageWithFilter:filter
                                              configuration:cfg
                                          completionHandler:^(CGImageRef img, NSError *e) {
                                              gg_handoff_store(h, img ? CGImageRetain(img) : NULL);
                                              dispatch_semaphore_signal(sem);
                                              dispatch_release(sem);
                                          }];
                if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(timeout_s * NSEC_PER_SEC))) != 0) {
                    gg_handoff_abandon(h);
                } else {
                    taken = gg_handoff_take(h); // the image outlives the pool: the caller releases it
                }
                dispatch_release(sem);
            } else if (h) {
                gg_handoff_discard(h); // no block was scheduled: drop both references
            }
            [filter release];
            [cfg release];
            [content release];
            if (taken) return taken;
        }
        if (err && !*err) *err = strdup("screen/mac: window capture failed (the window may be minimized, hidden or protected)");
        return NULL;
    }
    if (err) *err = strdup("screen/mac: window capture needs macOS 14 or newer");
    return NULL;
}
#endif

// gg_capture_window captures one window (RGBA, alpha 255) without bringing it
// to the front: pid plus title and/or frame identify it; max_edge bounds the
// long edge. Returns NULL on failure and sets *err (free with gg_free_string).
// *out_frame (x, y, w, h; points) receives the frame the capture used - the
// walk's, else the window's own bounds - so the caller can map coordinates.
uint8_t *gg_capture_window(int pid, const char *title, double x, double y, double w, double h, int max_edge, int show_cursor,
                           int *out_w, int *out_h, int *out_stride, double *out_frame, char **err) {
    @autoreleasepool {
#if GG_HAVE_SCK
        CGRect frame = CGRectMake(x, y, w, h);
        if ((frame.size.width <= 0 || frame.size.height <= 0)) {
            // No frame from the walk: the window's own bounds decide.
            SCShareableContent *probe = gg_shareable_content(2.0, false);
            SCWindow *pw = probe ? gg_find_window(probe, pid, title, x, y, w, h) : nil;
            if (pw) frame = pw.frame;
            [probe release];
        }
        if (frame.size.width <= 0 || frame.size.height <= 0) {
            if (err) *err = strdup("screen/mac: window has no frame");
            return NULL;
        }
        if (out_frame) {
            out_frame[0] = frame.origin.x; out_frame[1] = frame.origin.y;
            out_frame[2] = frame.size.width; out_frame[3] = frame.size.height;
        }
        // Pixels = points x the backing scale of the screen the window is on.
        double scale = [[NSScreen mainScreen] backingScaleFactor];
        for (NSScreen *s in [NSScreen screens]) {
            if (CGRectContainsPoint(s.frame, CGPointMake(frame.origin.x, frame.origin.y))) {
                scale = s.backingScaleFactor;
                break;
            }
        }
        int tw = (int)llround(frame.size.width * scale), th = (int)llround(frame.size.height * scale);
        gg_fit(tw, th, max_edge, &tw, &th);
        char *werr = NULL;
        CGImageRef img = gg_capture_window_sck(pid, title, frame.origin.x, frame.origin.y, frame.size.width, frame.size.height, tw, th, 4.0, show_cursor, &werr);
        if (werr) {
            if (err) *err = werr; else free(werr);
            return NULL;
        }
        if (!img) {
            if (err) *err = strdup("screen/mac: window capture failed");
            return NULL;
        }
        uint8_t *buf = gg_image_to_rgba(img, tw, th, out_w, out_h, out_stride);
        CGImageRelease(img);
        if (!buf && err) *err = strdup("screen/mac: out of memory");
        return buf;
#else
        if (err) *err = strdup("screen/mac: window capture needs ScreenCaptureKit (cgo build)");
        return NULL;
#endif
    }
}

// --- continuous capture (ScreenCaptureKit stream) ---------------------------
//
// The one-shot grab above pays ~60-80 ms per frame for the capture request
// round trip. A stream lets the compositor push frames as the screen changes
// (bounded by minimumFrameInterval), which is what the capture ring and the
// change-driven settle are designed around: a click's first visible frame
// arrives on its own instead of being polled for.

// gg_display_pixels returns the display's native pixel size (backing scale
// included) and true on success.
static bool gg_display_pixels(uint32_t display_id, int *pw, int *ph) {
    CGDisplayModeRef mode = CGDisplayCopyDisplayMode((CGDirectDisplayID)display_id);
    if (mode) {
        *pw = (int)CGDisplayModeGetPixelWidth(mode);
        *ph = (int)CGDisplayModeGetPixelHeight(mode);
        CGDisplayModeRelease(mode);
    }
    if (*pw <= 0 || *ph <= 0) {
        CGRect b = CGDisplayBounds((CGDirectDisplayID)display_id);
        *pw = (int)llround(b.size.width);
        *ph = (int)llround(b.size.height);
    }
    return *pw > 0 && *ph > 0;
}

#if GG_HAVE_SCK
@interface GGStreamDelegate : NSObject <SCStreamOutput, SCStreamDelegate>
@property (nonatomic, assign) void *cbCtx;
@property (nonatomic, assign) int64_t seq;
@property (nonatomic, assign) BOOL stopped;
@end

@implementation GGStreamDelegate

// ScreenCaptureKit is asked for BGRA; the pixels are swizzled to RGBA (alpha
// forced to 255) into a packed buffer so a Go image.NRGBA can wrap it without
// a conversion pass.
- (void)stream:(SCStream *)stream didOutputSampleBuffer:(CMSampleBufferRef)sampleBuffer ofType:(SCStreamOutputType)type {
    // The handler runs on our own serial queue, which has no implicit pool.
    @autoreleasepool {
        if (type != SCStreamOutputTypeScreen || !self.cbCtx) return;
        CVPixelBufferRef pb = CMSampleBufferGetImageBuffer(sampleBuffer);
        if (!pb) return;
        CVPixelBufferLockBaseAddress(pb, kCVPixelBufferLock_ReadOnly);
        const uint8_t *base = (const uint8_t *)CVPixelBufferGetBaseAddress(pb);
        size_t bpr = CVPixelBufferGetBytesPerRow(pb);
        int w = (int)CVPixelBufferGetWidth(pb), h = (int)CVPixelBufferGetHeight(pb);
        if (base && w > 0 && h > 0) {
            size_t stride = (size_t)w * 4;
            uint8_t *rgba = (uint8_t *)malloc(stride * (size_t)h);
            if (rgba) {
                for (int y = 0; y < h; y++) {
                    const uint8_t *src = base + (size_t)y * bpr;
                    uint8_t *dst = rgba + (size_t)y * stride;
                    for (int x = 0; x < w; x++) {
                        dst[0] = src[2];
                        dst[1] = src[1];
                        dst[2] = src[0];
                        dst[3] = 255;
                        src += 4;
                        dst += 4;
                    }
                }
                self.seq++;
                // The cgo-exported Go receiver copies the pixels; see stream.go.
                ggGoStreamFrame(self.cbCtx, rgba, w, h, (int)stride, CACurrentMediaTime(), self.seq);
                free(rgba);
            }
        }
        CVPixelBufferUnlockBaseAddress(pb, kCVPixelBufferLock_ReadOnly);
    }
}

- (void)stream:(SCStream *)stream didStopWithError:(NSError *)error {
    self.stopped = YES;
}

@end

@interface GGStreamEntry : NSObject
@property (nonatomic, retain) SCStream *stream;
@property (nonatomic, retain) GGStreamDelegate *delegate;
@property (nonatomic, retain) dispatch_queue_t queue;
@end

@implementation GGStreamEntry
- (void)dealloc {
    [_stream release];
    [_delegate release];
    [_queue release];
    [super dealloc];
}
@end

static NSMutableDictionary *gg_streams = nil;
#endif

int gg_stream_start(uint32_t display_id, int max_edge, double fps, int show_cursor, void *ctx, char **err) {
    @autoreleasepool {
#if GG_HAVE_SCK
    if (@available(macOS 14.0, *)) {
        NSLock *lock = gg_lock();
        [lock lock];
        if (!gg_streams) gg_streams = [[NSMutableDictionary alloc] init];
        BOOL running = gg_streams[@(display_id)] != nil;
        [lock unlock];
        if (running) {
            gg_set_err(err, @"a capture stream is already running for this display");
            return -1;
        }
        SCShareableContent *content = gg_shareable_content(2.0, false);
        if (!content) {
            gg_set_err(err, @"ScreenCaptureKit shareable content unavailable");
            return -1;
        }
        SCDisplay *target = nil;
        for (SCDisplay *d in content.displays) {
            if (d.displayID == display_id) {
                target = d;
                break;
            }
        }
        if (!target) {
            [content release];
            gg_set_err(err, @"display not found in the shareable content");
            return -1;
        }
        int pw = 0, ph = 0;
        gg_display_pixels(display_id, &pw, &ph);
        int tw = 0, th = 0;
        gg_fit(pw, ph, max_edge, &tw, &th);

        SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:target excludingWindows:@[]];
        SCStreamConfiguration *cfg = [[SCStreamConfiguration alloc] init];
        cfg.width = (size_t)tw;
        cfg.height = (size_t)th;
        cfg.scalesToFit = YES;
        cfg.pixelFormat = kCVPixelFormatType_32BGRA;
        cfg.showsCursor = show_cursor ? YES : NO;
        int rate = fps > 0 ? (int)(fps + 0.5) : 4;
        if (rate < 1) rate = 1;
        if (rate > 60) rate = 60;
        cfg.minimumFrameInterval = CMTimeMake(1, rate);
        cfg.queueDepth = 3;

        GGStreamDelegate *del = [[GGStreamDelegate alloc] init];
        del.cbCtx = ctx;
        SCStream *stream = [[SCStream alloc] initWithFilter:filter configuration:cfg delegate:del];
        dispatch_queue_t queue = dispatch_queue_create("dev.ggcode.screen.stream", DISPATCH_QUEUE_SERIAL);
        NSError *opErr = nil;
        BOOL ok = [stream addStreamOutput:del type:SCStreamOutputTypeScreen sampleHandlerQueue:queue error:&opErr];
        // The start error is autoreleased on the callback queue; keep a +1 copy
        // of its description, the raw NSError may be gone by the time we read it.
        __block NSString *startErrDesc = nil;
        if (ok) {
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            if (sem) {
                dispatch_retain(sem); // the completion block's reference; it may run after the timeout
                [stream startCaptureWithCompletionHandler:^(NSError *e) {
                    startErrDesc = [e.localizedDescription copy];
                    dispatch_semaphore_signal(sem);
                    dispatch_release(sem);
                }];
                if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC)) != 0) {
                    ok = NO;
                    opErr = [NSError errorWithDomain:@"dev.ggcode.screen" code:1
                                            userInfo:@{NSLocalizedDescriptionKey: @"startCapture timed out"}];
                } else if (startErrDesc) {
                    ok = NO;
                }
                dispatch_release(sem);
            } else { // allocation failure: cannot wait for the start
                ok = NO;
                opErr = [NSError errorWithDomain:@"dev.ggcode.screen" code:2
                                        userInfo:@{NSLocalizedDescriptionKey: @"startCapture: out of memory"}];
            }
        }
        [filter release];
        [cfg release];
        [content release];
        if (!ok) {
            gg_set_err(err, startErrDesc ? startErrDesc : (opErr ? opErr.localizedDescription : @"stream setup failed"));
            [startErrDesc release];
            [stream release];
            [del release];
            return -1;
        }
        GGStreamEntry *entry = [[GGStreamEntry alloc] init];
        entry.stream = stream;
        entry.delegate = del;
        entry.queue = queue;
        [lock lock];
        gg_streams[@(display_id)] = entry;
        [lock unlock];
        [entry release];
        [stream release];
        [del release];
        return 0;
    }
    gg_set_err(err, @"ScreenCaptureKit streams need macOS 14 or later");
    return -1;
#else
    (void)display_id; (void)max_edge; (void)fps; (void)show_cursor; (void)ctx;
    gg_set_err(err, @"built without ScreenCaptureKit");
    return -1;
#endif
    }
}

void gg_stream_stop(uint32_t display_id) {
    @autoreleasepool {
#if GG_HAVE_SCK
    if (@available(macOS 14.0, *)) {
        NSLock *lock = gg_lock();
        [lock lock];
        GGStreamEntry *entry = [gg_streams[@(display_id)] retain];
        [gg_streams removeObjectForKey:@(display_id)];
        [lock unlock];
        if (!entry) return;
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        if (sem) { // NULL only under allocation failure: the entry is retired anyway, just do not wait
            dispatch_retain(sem); // the completion block's reference; it may run after the timeout
            [entry.stream stopCaptureWithCompletionHandler:^(NSError *e) {
                dispatch_semaphore_signal(sem);
                dispatch_release(sem);
            }];
            dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC));
            dispatch_release(sem);
        }
        [entry release];
    }
#else
    (void)display_id;
#endif
    }
}

uint8_t *gg_capture_display(uint32_t display_id, int max_edge, int show_cursor, const char *backend,
                            int *out_w, int *out_h, int *out_stride, char **err) {
    @autoreleasepool {
    int pw = 0, ph = 0;
    gg_display_pixels(display_id, &pw, &ph);
    int tw = 0, th = 0;
    gg_fit(pw, ph, max_edge, &tw, &th);

    // CGDisplayCreateImage is obsoleted in the macOS 15 SDK, so ScreenCaptureKit
    // is the only in-process capture API; callers fall back to the screencapture
    // CLI on systems without it (macOS < 14).
    NSString *want = backend ? [NSString stringWithUTF8String:backend] : @"auto";
    if (want.length == 0) want = @"auto";
    if ([want isEqualToString:@"cg"]) {
        gg_set_err(err, @"the CGDisplayCreateImage backend is unavailable in this SDK; use ScreenCaptureKit");
        return NULL;
    }
    CGImageRef img = NULL;
#if GG_HAVE_SCK
    img = gg_capture_sck(display_id, tw, th, 2.0, show_cursor);
#endif
    if (!img) {
        gg_set_err(err, @"ScreenCaptureKit capture failed (macOS 14+ and Screen Recording permission required)");
        return NULL;
    }
    uint8_t *buf = gg_image_to_rgba(img, tw, th, out_w, out_h, out_stride);
    CFRelease(img);
    if (!buf) {
        gg_set_err(err, @"image conversion failed");
        return NULL;
    }
    return buf;
    }
}

void gg_free_buffer(void *p) { free(p); }
void gg_free_string(char *p) { free(p); }

// --- accessibility ---------------------------------------------------------

static NSString *gg_ax_str(AXUIElementRef el, CFStringRef attr) {
    CFTypeRef v = NULL;
    if (AXUIElementCopyAttributeValue(el, attr, &v) != kAXErrorSuccess || !v) return nil;
    NSString *out = nil;
    if (CFGetTypeID(v) == CFStringGetTypeID()) {
        out = [(NSString *)v copy];
    }
    CFRelease(v);
    return out ? [out autorelease] : nil;
}

static bool gg_ax_bool(AXUIElementRef el, CFStringRef attr, bool def) {
    CFTypeRef v = NULL;
    if (AXUIElementCopyAttributeValue(el, attr, &v) != kAXErrorSuccess || !v) return def;
    bool out = def;
    if (CFGetTypeID(v) == CFBooleanGetTypeID()) {
        out = CFBooleanGetValue((CFBooleanRef)v);
    } else if (CFGetTypeID(v) == CFNumberGetTypeID()) {
        int n = 0;
        if (CFNumberGetValue((CFNumberRef)v, kCFNumberIntType, &n)) out = n != 0;
    }
    CFRelease(v);
    return out;
}

static bool gg_ax_frame(AXUIElementRef el, double *x, double *y, double *w, double *h) {
    CFTypeRef p = NULL, s = NULL;
    bool ok = false;
    if (AXUIElementCopyAttributeValue(el, kAXPositionAttribute, &p) == kAXErrorSuccess && p &&
        AXUIElementCopyAttributeValue(el, kAXSizeAttribute, &s) == kAXErrorSuccess && s) {
        if (CFGetTypeID(p) == AXValueGetTypeID() && CFGetTypeID(s) == AXValueGetTypeID()) {
            CGPoint pt;
            CGSize sz;
            if (AXValueGetValue((AXValueRef)p, kAXValueCGPointType, &pt) &&
                AXValueGetValue((AXValueRef)s, kAXValueCGSizeType, &sz)) {
                *x = pt.x;
                *y = pt.y;
                *w = sz.width;
                *h = sz.height;
                ok = true;
            }
        }
    }
    if (p) CFRelease(p);
    if (s) CFRelease(s);
    return ok;
}

// gg_ax_children returns a +1 CFArray of child AXUIElements, or NULL.
static CFArrayRef gg_ax_children(AXUIElementRef el) {
    CFTypeRef v = NULL;
    if (AXUIElementCopyAttributeValue(el, kAXChildrenAttribute, &v) != kAXErrorSuccess || !v) return NULL;
    if (CFGetTypeID(v) != CFArrayGetTypeID()) {
        CFRelease(v);
        return NULL;
    }
    return (CFArrayRef)v;
}

static NSSet *gg_interactive_roles(void) {
    static NSSet *s = nil;
    if (!s) {
        s = [[NSSet alloc] initWithArray:@[
            @"AXButton", @"AXCheckBox", @"AXRadioButton", @"AXTextField", @"AXTextArea",
            @"AXSecureTextField", @"AXPopUpButton", @"AXComboBox", @"AXMenuItem",
            @"AXMenuBarItem", @"AXLink", @"AXTab", @"AXSlider", @"AXIncrementor",
            @"AXDisclosureTriangle", @"AXRow", @"AXCell", @"AXMenuButton", @"AXAction",
            @"AXSwitch", @"AXToggle", @"AXToolbarItem", @"AXImage"
        ]];
    }
    return s;
}

static NSSet *gg_leaf_roles(void) {
    static NSSet *s = nil;
    if (!s) {
        s = [[NSSet alloc] initWithArray:@[@"AXTextArea", @"AXStaticText", @"AXTextField", @"AXImage", @"AXSecureTextField"]];
    }
    return s;
}

// gg_ax_actions lists the action names an element supports (AXPress,
// AXConfirm, AXScrollToVisible, ...): what a background action can do with it.
static NSArray *gg_ax_actions(AXUIElementRef el) {
    CFArrayRef names = NULL;
    if (AXUIElementCopyActionNames(el, &names) != kAXErrorSuccess || !names) return nil;
    NSArray *out = [(NSArray *)names copy];
    CFRelease(names);
    return [out autorelease];
}

static void gg_ax_walk(AXUIElementRef el, int depth, int max_depth, int max_nodes, int child_cap,
                       double deadline, NSMutableArray *els, NSMutableArray *handles, int *action_queries,
                       int *nodes, NSString **truncated,
                       NSString *parent_path) {
    if (depth > max_depth) {
        if (!*truncated) *truncated = @"depth";
        return;
    }
    if (*nodes >= max_nodes) {
        if (!*truncated) *truncated = @"nodes";
        return;
    }
    if (CACurrentMediaTime() > deadline) {
        if (!*truncated) *truncated = @"time";
        return;
    }
    (*nodes)++;
    NSString *role = gg_ax_str(el, kAXRoleAttribute) ?: @"";
    NSString *subrole = gg_ax_str(el, kAXSubroleAttribute) ?: @"";
    bool secure = [subrole isEqualToString:@"AXSecureTextField"] || [role isEqualToString:@"AXSecureTextField"];
    NSString *name = gg_ax_str(el, kAXTitleAttribute) ?: @"";
    NSString *desc = @"";
    NSString *value = @"";
    // description/value are only fallbacks for the label (#1321): two AX
    // round-trips are skipped whenever the title is already there. A secure
    // field's value is never read back.
    if (name.length == 0 && !secure) {
        desc = gg_ax_str(el, kAXDescriptionAttribute) ?: @"";
        if (desc.length == 0) value = gg_ax_str(el, kAXValueAttribute) ?: @"";
    }
    double x = 0, y = 0, w = 0, h = 0;
    bool has_frame = gg_ax_frame(el, &x, &y, &w, &h);
    bool enabled = gg_ax_bool(el, kAXEnabledAttribute, true);
    NSString *path = [parent_path stringByAppendingFormat:@"/%@", role.length ? role : @"?"];
    NSString *label = name.length ? name : (desc.length ? desc : value);
    // A text area's value can be kilobytes; keep the walk JSON bounded (the
    // screenshot carries the full content).
    if (label.length > 500) {
        label = [[label substringToIndex:500] stringByAppendingString:@"…"];
    }
    if (has_frame || label.length > 0) {
        NSMutableDictionary *d = [NSMutableDictionary dictionaryWithDictionary:@{
            @"role": role,
            @"label": label ?: @"",
            @"x": @(has_frame ? x : 0),
            @"y": @(has_frame ? y : 0),
            @"w": @(has_frame ? w : 0),
            @"h": @(has_frame ? h : 0),
            @"depth": @(depth),
            @"enabled": @(enabled),
            @"path": path,
            @"interactive": @([gg_interactive_roles() containsObject:role]),
            @"secure": @(secure)
        }];
        // One IPC per interactive element, bounded: the actions tell the
        // planner what a background (accessibility) action can do here.
        if ([gg_interactive_roles() containsObject:role] && *action_queries < 200) {
            (*action_queries)++;
            NSArray *acts = gg_ax_actions(el);
            if (acts.count) d[@"actions"] = acts;
        }
        [els addObject:d];
        // handles[i] is the live AXUIElement of els[i] for the snapshot's
        // lifetime; the element stays addressable after the walk returns.
        if (handles) [handles addObject:(id)el];
    }
    // Leaf roles have no useful children, and a huge child list (a terminal
    // grid, a 500-row table) would eat the budget: skip both and let the
    // screenshot carry them. A closed menu reports a 0x0 frame and its items
    // sit off-screen.
    if ([gg_leaf_roles() containsObject:role]) return;
    if (([role isEqualToString:@"AXMenu"] || [role isEqualToString:@"AXMenuItem"]) && !(has_frame && w > 0 && h > 0)) {
        return;
    }
    CFArrayRef kids = gg_ax_children(el);
    if (!kids) return;
    CFIndex n = CFArrayGetCount(kids);
    if (n > child_cap) {
        if (!*truncated) *truncated = @"child_cap";
        CFRelease(kids);
        return;
    }
    for (CFIndex i = 0; i < n; i++) {
        AXUIElementRef kid = (AXUIElementRef)CFArrayGetValueAtIndex(kids, i);
        if (!kid || CFGetTypeID(kid) != AXUIElementGetTypeID()) continue;
        gg_ax_walk(kid, depth + 1, max_depth, max_nodes, child_cap, deadline, els, handles, action_queries, nodes, truncated, path);
        if (*nodes >= max_nodes || CACurrentMediaTime() > deadline) {
            if (!*truncated) *truncated = *nodes >= max_nodes ? @"nodes" : @"time";
            break;
        }
    }
    CFRelease(kids);
}

// gg_frontmost_window_owner returns the pid owning the frontmost normal
// window (CGWindowList order = front to back).
static pid_t gg_frontmost_window_owner(void) {
    CFArrayRef list = CGWindowListCopyWindowInfo(kCGWindowListOptionOnScreenOnly | kCGWindowListExcludeDesktopElements, kCGNullWindowID);
    if (!list) return 0;
    pid_t owner = 0;
    NSArray *windows = (__bridge NSArray *)list;
    for (NSDictionary *w in windows) {
        if ([w[(id)kCGWindowLayer] integerValue] != 0) continue;
        CGRect b = CGRectZero;
        if (!CGRectMakeWithDictionaryRepresentation((CFDictionaryRef)w[(id)kCGWindowBounds], &b)) continue;
        if (b.size.width < 50 || b.size.height < 50) continue;
        owner = [w[(id)kCGWindowOwnerPID] intValue];
        break;
    }
    CFRelease(list);
    return owner;
}

// gg_ax_snap is a retained walk: the live AXUIElements of the reported list
// (same order) plus the application element, so an action can address an
// element after the walk returned. Freed with gg_ax_snap_free.
typedef struct {
    NSMutableArray *handles;   // AXUIElementRef per reported element
    AXUIElementRef app;
    pid_t pid;
} gg_ax_snap;

// gg_ax_walk_app walks one process and returns the result dictionary, or
// nil when the process has no accessibility element. *out_snap, when given,
// receives the retained elements (caller frees); otherwise they are released.
static NSDictionary *gg_ax_walk_app(pid_t pid, int max_depth, int max_nodes, int budget_ms, int child_cap,
                                    gg_ax_snap **out_snap) {
    NSRunningApplication *info = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
    AXUIElementRef app = AXUIElementCreateApplication(pid);
    if (!app) {
        return nil;
    }
    // A hung or busy app must not stall the walk for the default 6 s per
    // message: every attribute read and action through this element (and the
    // elements derived from it) gives up after 1 s and reports the error.
    AXUIElementSetMessagingTimeout(app, 1.0);
    // Chromium and Electron apps only build their accessibility tree once
    // an assistive client announces itself, the way VoiceOver and
    // ChromeDriver do by setting AXEnhancedUserInterface on the
    // application element. Without it the walk sees the menu bar and the
    // window title but no web content (seen live with Chrome in --app
    // mode: 201 nodes, not a single button or field). The tree is built
    // asynchronously after the announcement, so the first walk of a
    // process waits a moment; later walks find it ready.
    static NSMutableSet *announced = nil;
    if (!announced) announced = [[NSMutableSet alloc] init];
    NSNumber *pidnum = @(pid);
    if (![announced containsObject:pidnum]) {
        [announced addObject:pidnum];
        AXUIElementSetAttributeValue(app, CFSTR("AXEnhancedUserInterface"), kCFBooleanTrue);
        [NSThread sleepForTimeInterval:0.25];
    }
    if (max_depth <= 0) max_depth = 8;
    if (max_nodes <= 0) max_nodes = 700;
    if (child_cap <= 0) child_cap = 80;
    if (budget_ms <= 0) budget_ms = 2500;
    double deadline = CACurrentMediaTime() + (double)budget_ms / 1000.0;
    NSMutableArray *els = [NSMutableArray array];
    NSMutableArray *handles = out_snap ? [[NSMutableArray alloc] init] : nil;
    int action_queries = 0;
    int nodes = 0;
    NSString *truncated = nil;

    // An open menu is a separate AX surface: walk it first so its items get
    // refs even when the main window's tree eats the budget. A menu is open
    // iff its frame is non-zero (closed menus report 0x0).
    CFTypeRef mbar = NULL;
    if (AXUIElementCopyAttributeValue(app, CFSTR("AXMenuBar"), &mbar) == kAXErrorSuccess && mbar) {
        if (CFGetTypeID(mbar) == AXUIElementGetTypeID()) {
            CFArrayRef items = gg_ax_children((AXUIElementRef)mbar);
            if (items) {
                for (CFIndex i = 0; i < CFArrayGetCount(items); i++) {
                    AXUIElementRef item = (AXUIElementRef)CFArrayGetValueAtIndex(items, i);
                    if (!item || CFGetTypeID(item) != AXUIElementGetTypeID()) continue;
                    CFArrayRef menus = gg_ax_children(item);
                    if (!menus) continue;
                    for (CFIndex m = 0; m < CFArrayGetCount(menus); m++) {
                        AXUIElementRef menu = (AXUIElementRef)CFArrayGetValueAtIndex(menus, m);
                        double mx = 0, my = 0, mw = 0, mh = 0;
                        if (!menu || CFGetTypeID(menu) != AXUIElementGetTypeID()) continue;
                        if (gg_ax_frame(menu, &mx, &my, &mw, &mh) && mw > 0 && mh > 0) {
                            NSString *mpath = [NSString stringWithFormat:@"/AXMenuBar[0]/AXMenuBarItem[%ld]", (long)i];
                            gg_ax_walk(menu, 0, max_depth, max_nodes, child_cap, deadline, els, handles, &action_queries, &nodes, &truncated, mpath);
                        }
                    }
                    CFRelease(menus);
                }
                CFRelease(items);
            }
        }
        CFRelease(mbar);
    }

    gg_ax_walk(app, 0, max_depth, max_nodes, child_cap, deadline, els, handles, &action_queries, &nodes, &truncated, @"");

    NSString *win = @"";
    CFTypeRef fw = NULL;
    if (AXUIElementCopyAttributeValue(app, kAXFocusedWindowAttribute, &fw) == kAXErrorSuccess && fw) {
        if (CFGetTypeID(fw) == AXUIElementGetTypeID()) {
            NSString *t = gg_ax_str((AXUIElementRef)fw, kAXTitleAttribute);
            if (t) win = t;
        }
        CFRelease(fw);
    }
    NSDictionary *out = @{
        @"app": info.localizedName ?: @"",
        @"bundle": info.bundleIdentifier ?: @"",
        @"pid": @(pid),
        @"window": win ?: @"",
        @"truncated": (truncated != nil) ? @YES : @NO,
        @"truncated_reason": truncated ?: @"",
        @"elements": els
    };
    if (out_snap) {
        gg_ax_snap *s = (gg_ax_snap *)malloc(sizeof(gg_ax_snap));
        if (s) {
            s->handles = handles;
            s->app = app;
            s->pid = pid;
            *out_snap = s;
            return out;
        }
    }
    if (handles) CFRelease(handles);
    CFRelease(app);
    return out;
}

// gg_ax_tree_snap walks the frontmost application (pid 0) or a given process
// and hands out a snapshot handle with the JSON. The JSON must be freed with
// gg_free_string, the snapshot with gg_ax_snap_free.
char *gg_ax_tree_snap(int pid, int max_depth, int max_nodes, int budget_ms, int child_cap, uintptr_t *out_snap) {
    @autoreleasepool {
        NSMutableArray *candidates = [NSMutableArray array];
        if (pid <= 0) {
            // The frontmost application is the first candidate. A process that
            // just died stays registered as frontmost until something else is
            // activated, and its tree is empty (seen live: after the browser of
            // the previous task was killed, every walk of the next one returned 0
            // elements for the window owner of the frontmost normal window).
            NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
            if (front && !front.terminated) [candidates addObject:@(front.processIdentifier)];
            pid_t owner = gg_frontmost_window_owner();
            if (owner > 0 && ![candidates containsObject:@(owner)]) [candidates addObject:@(owner)];
        } else {
            [candidates addObject:@(pid)];
        }
        if (candidates.count == 0) {
            return strdup("{\"error\":\"no frontmost application\"}");
        }
        NSDictionary *out = nil;
        gg_ax_snap *snap = NULL;
        for (NSNumber *cand in candidates) {
            gg_ax_snap *cand_snap = NULL;
            NSDictionary *res = gg_ax_walk_app(cand.intValue, max_depth, max_nodes, budget_ms, child_cap, &cand_snap);
            if (!res) continue;
            if (snap) gg_ax_snap_free((uintptr_t)snap); // an earlier candidate with no elements: superseded
            snap = cand_snap;
            out = res;
            if ([res[@"elements"] count] > 0) break;
        }
        if (!out) {
            return strdup("{\"error\":\"cannot create application element\"}");
        }
        NSData *json = [NSJSONSerialization dataWithJSONObject:out options:0 error:NULL];
        if (!json) {
            gg_ax_snap_free((uintptr_t)snap);
            return NULL;
        }
        NSString *s = [[NSString alloc] initWithData:json encoding:NSUTF8StringEncoding];
        char *res = s ? strdup([s UTF8String]) : NULL;
        [s release];
        if (!res) {
            gg_ax_snap_free((uintptr_t)snap);
            return NULL;
        }
        if (out_snap) *out_snap = (uintptr_t)snap; else gg_ax_snap_free((uintptr_t)snap);
        return res;
    }
}

char *gg_ax_tree(int max_depth, int max_nodes, int budget_ms, int child_cap) {
    return gg_ax_tree_snap(0, max_depth, max_nodes, budget_ms, child_cap, NULL);
}

void gg_ax_snap_free(uintptr_t h) {
    gg_ax_snap *s = (gg_ax_snap *)h;
    if (!s) return;
    if (s->handles) CFRelease(s->handles);
    if (s->app) CFRelease(s->app);
    free(s);
}

static AXUIElementRef gg_ax_el(gg_ax_snap *s, int idx) {
    if (!s || !s->handles || idx < 0 || idx >= CFArrayGetCount((CFArrayRef)s->handles)) return NULL;
    AXUIElementRef el = (AXUIElementRef)CFArrayGetValueAtIndex((CFArrayRef)s->handles, idx);
    return (el && CFGetTypeID(el) == AXUIElementGetTypeID()) ? el : NULL;
}

// gg_ax_error maps an AXError to the message Go reports.
static char *gg_ax_error(const char *what, AXError err) {
    const char *reason = "unknown error";
    switch (err) {
        case kAXErrorFailure: reason = "the application rejected the request"; break;
        case kAXErrorIllegalArgument: reason = "illegal argument"; break;
        case kAXErrorInvalidUIElement: reason = "the element is gone (the app closed or rebuilt its UI); observe again"; break;
        case kAXErrorCannotComplete: reason = "the application did not answer in time (busy or hung)"; break;
        case kAXErrorAttributeUnsupported: reason = "the element does not support this attribute"; break;
        case kAXErrorActionUnsupported: reason = "the element supports no such action"; break;
        case kAXErrorNotificationUnsupported: reason = "notification unsupported"; break;
        case kAXErrorNotImplemented: reason = "not implemented by the application"; break;
        default: break;
    }
    char buf[256];
    snprintf(buf, sizeof(buf), "%s: %s (AXError %d)", what, reason, (int)err);
    return strdup(buf);
}

char *gg_ax_perform(uintptr_t h, int idx, const char *action) {
    @autoreleasepool {
        AXUIElementRef el = gg_ax_el((gg_ax_snap *)h, idx);
        if (!el) return strdup("element index out of range: observe again");
        CFStringRef name = CFStringCreateWithCString(NULL, action ?: "", kCFStringEncodingUTF8);
        AXError err = AXUIElementPerformAction(el, name);
        CFRelease(name);
        return err == kAXErrorSuccess ? NULL : gg_ax_error(action ?: "action", err);
    }
}

char *gg_ax_set_value(uintptr_t h, int idx, const char *value) {
    @autoreleasepool {
        AXUIElementRef el = gg_ax_el((gg_ax_snap *)h, idx);
        if (!el) return strdup("element index out of range: observe again");
        CFStringRef v = CFStringCreateWithCString(NULL, value ?: "", kCFStringEncodingUTF8);
        AXError err = AXUIElementSetAttributeValue(el, kAXValueAttribute, v);
        CFRelease(v);
        return err == kAXErrorSuccess ? NULL : gg_ax_error("set value", err);
    }
}

// gg_ax_insert_text sets the selected text range of a text element: text goes
// in at the caret (or replaces the selection) without a keystroke, so the
// app needs neither focus nor the frontmost slot.
char *gg_ax_insert_text(uintptr_t h, int idx, const char *text) {
    @autoreleasepool {
        AXUIElementRef el = gg_ax_el((gg_ax_snap *)h, idx);
        if (!el) return strdup("element index out of range: observe again");
        CFStringRef v = CFStringCreateWithCString(NULL, text ?: "", kCFStringEncodingUTF8);
        AXError err = AXUIElementSetAttributeValue(el, CFSTR("AXSelectedText"), v);
        CFRelease(v);
        return err == kAXErrorSuccess ? NULL : gg_ax_error("insert text", err);
    }
}

char *gg_ax_set_focused(uintptr_t h, int idx, int focused) {
    @autoreleasepool {
        AXUIElementRef el = gg_ax_el((gg_ax_snap *)h, idx);
        if (!el) return strdup("element index out of range: observe again");
        AXError err = AXUIElementSetAttributeValue(el, kAXFocusedAttribute, focused ? kCFBooleanTrue : kCFBooleanFalse);
        return err == kAXErrorSuccess ? NULL : gg_ax_error("set focused", err);
    }
}

// gg_ax_value reads an element's value; *err is set (free with gg_free_string)
// when NULL is returned.
char *gg_ax_value(uintptr_t h, int idx, char **err) {
    @autoreleasepool {
        AXUIElementRef el = gg_ax_el((gg_ax_snap *)h, idx);
        if (!el) {
            if (err) *err = strdup("element index out of range: observe again");
            return NULL;
        }
        CFTypeRef v = NULL;
        AXError e = AXUIElementCopyAttributeValue(el, kAXValueAttribute, &v);
        if (e != kAXErrorSuccess) {
            if (err) *err = gg_ax_error("read value", e);
            return NULL;
        }
        if (!v) return strdup("");
        char *out = NULL;
        if (CFGetTypeID(v) == CFStringGetTypeID()) {
            out = strdup([(__bridge NSString *)v UTF8String]);
        } else {
            out = strdup("");
        }
        CFRelease(v);
        return out;
    }
}

// gg_ax_focused returns the app's own focused element (what the app would
// type into), or NULL when it has none. Caller releases. It lives on even when
// the app is not frontmost: typing by value goes there.
static AXUIElementRef gg_ax_focused(gg_ax_snap *s) {
    if (!s || !s->app) return NULL;
    CFTypeRef f = NULL;
    if (AXUIElementCopyAttributeValue(s->app, kAXFocusedUIElementAttribute, &f) != kAXErrorSuccess || !f) return NULL;
    if (CFGetTypeID(f) != AXUIElementGetTypeID()) {
        CFRelease(f);
        return NULL;
    }
    return (AXUIElementRef)f;
}

// gg_ax_focused_index reports which reported element is the app's focused
// one, or -1.
int gg_ax_focused_index(uintptr_t h) {
    @autoreleasepool {
        gg_ax_snap *s = (gg_ax_snap *)h;
        AXUIElementRef f = gg_ax_focused(s);
        if (!f) return -1;
        int idx = -1;
        if (s && s->handles) {
            for (CFIndex i = 0; i < CFArrayGetCount((CFArrayRef)s->handles); i++) {
                if (CFEqual(f, CFArrayGetValueAtIndex((CFArrayRef)s->handles, i))) {
                    idx = (int)i;
                    break;
                }
            }
        }
        CFRelease(f);
        return idx;
    }
}

char *gg_ax_focused_insert_text(uintptr_t h, const char *text) {
    @autoreleasepool {
        AXUIElementRef f = gg_ax_focused((gg_ax_snap *)h);
        if (!f) return strdup("the application has no focused element; pass ref=@dN of a text field");
        CFStringRef v = CFStringCreateWithCString(NULL, text ?: "", kCFStringEncodingUTF8);
        AXError err = AXUIElementSetAttributeValue(f, CFSTR("AXSelectedText"), v);
        CFRelease(v);
        CFRelease(f);
        return err == kAXErrorSuccess ? NULL : gg_ax_error("insert text into the focused element", err);
    }
}

char *gg_ax_focused_set_value(uintptr_t h, const char *value) {
    @autoreleasepool {
        AXUIElementRef f = gg_ax_focused((gg_ax_snap *)h);
        if (!f) return strdup("the application has no focused element; pass ref=@dN of a text field");
        CFStringRef v = CFStringCreateWithCString(NULL, value ?: "", kCFStringEncodingUTF8);
        AXError err = AXUIElementSetAttributeValue(f, kAXValueAttribute, v);
        CFRelease(v);
        CFRelease(f);
        return err == kAXErrorSuccess ? NULL : gg_ax_error("set the focused element's value", err);
    }
}

int gg_find_pid(const char *query) {
    @autoreleasepool {
        if (!query || !*query) return 0;
        NSString *q = [NSString stringWithUTF8String:query];
        NSInteger numeric = [q integerValue];
        if (numeric > 0 && [[NSString stringWithFormat:@"%ld", (long)numeric] isEqualToString:q]) {
            return (int)numeric;
        }
        NSArray *apps = [NSRunningApplication runningApplicationsWithBundleIdentifier:q];
        if (apps.count > 0) return (int)[(NSRunningApplication *)apps[0] processIdentifier];
        for (NSRunningApplication *app in [[NSWorkspace sharedWorkspace] runningApplications]) {
            if ([app.localizedName caseInsensitiveCompare:q] == NSOrderedSame) return (int)app.processIdentifier;
        }
        // A prefix matches too ("Text" for TextEdit); among several matches
        // a running one wins.
        NSRunningApplication *best = nil;
        for (NSRunningApplication *app in [[NSWorkspace sharedWorkspace] runningApplications]) {
            if ([app.localizedName rangeOfString:q options:NSCaseInsensitiveSearch | NSAnchoredSearch].location != NSNotFound) {
                if (!best || (best.terminated && !app.terminated)) best = app;
            }
        }
        return best ? (int)best.processIdentifier : 0;
    }
}

char *gg_focused_app(void) {
    @autoreleasepool {
        NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
        if (!front) return strdup("{\"error\":\"no frontmost application\"}");
        NSDictionary *out = @{
            @"name": front.localizedName ?: @"",
            @"bundle": front.bundleIdentifier ?: @"",
            @"pid": @(front.processIdentifier)
        };
        NSData *json = [NSJSONSerialization dataWithJSONObject:out options:0 error:NULL];
        if (!json) return NULL;
        NSString *s = [[NSString alloc] initWithData:json encoding:NSUTF8StringEncoding];
        char *res = s ? strdup([s UTF8String]) : NULL;
        [s release];
        return res;
    }
}
