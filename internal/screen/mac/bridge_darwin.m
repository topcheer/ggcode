// Objective-C bridge for the macOS screen-control backend.
//
// Compiled only with cgo on darwin (bridge.go imports "C"); the package's
// !cgo stub keeps CGO_ENABLED=0 cross-builds working. All functions fail soft.

#import <Foundation/Foundation.h>
#import <AppKit/AppKit.h>
#import <ApplicationServices/ApplicationServices.h>
#import <CoreGraphics/CoreGraphics.h>
#import <QuartzCore/QuartzCore.h>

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
    if (!refresh && gg_content_cache && (CACurrentMediaTime() - gg_content_time) < 10.0) {
        SCShareableContent *cached = [gg_content_cache retain];
        [lock unlock];
        return cached;
    }
    __block SCShareableContent *content = nil;
    dispatch_semaphore_t sem = dispatch_semaphore_create(0);
    [SCShareableContent getShareableContentWithCompletionHandler:^(SCShareableContent *c, NSError *e) {
        if (c) content = [c retain];
        dispatch_semaphore_signal(sem);
    }];
    if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(timeout_s * NSEC_PER_SEC))) != 0) {
        [lock unlock];
        return nil;
    }
    if (content) {
        [gg_content_cache release];
        gg_content_cache = [content retain];
        gg_content_time = CACurrentMediaTime();
    }
    [lock unlock];
    return content;
}

// One-shot ScreenCaptureKit grab (macOS 14+). SCK downscales in the compositor
// and shows the cursor unless show_cursor is false; the bridge holds no
// long-lived stream in v1.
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
            SCContentFilter *filter = [[SCContentFilter alloc] initWithDisplay:target excludingWindows:@[]];
            SCStreamConfiguration *cfg = [[SCStreamConfiguration alloc] init];
            cfg.width = (size_t)tw;
            cfg.height = (size_t)th;
            cfg.showsCursor = show_cursor ? YES : NO;
            cfg.scalesToFit = YES;
            __block CGImageRef shot = NULL;
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            [SCScreenshotManager captureImageWithFilter:filter
                                          configuration:cfg
                                      completionHandler:^(CGImageRef img, NSError *err) {
                                          if (img) shot = CGImageRetain(img);
                                          dispatch_semaphore_signal(sem);
                                      }];
            if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, (int64_t)(timeout_s * NSEC_PER_SEC))) != 0) {
                shot = NULL;
            }
            [filter release];
            [cfg release];
            [content release];
            if (shot) return shot;
            // Failed with possibly stale content: retry once with a refresh.
        }
    }
    return NULL;
}
#endif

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
        if (ok) {
            dispatch_semaphore_t sem = dispatch_semaphore_create(0);
            __block NSError *startErr = nil;
            [stream startCaptureWithCompletionHandler:^(NSError *e) {
                startErr = e;
                dispatch_semaphore_signal(sem);
            }];
            if (dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 3 * NSEC_PER_SEC)) != 0) {
                ok = NO;
                opErr = [NSError errorWithDomain:@"dev.ggcode.screen" code:1
                                        userInfo:@{NSLocalizedDescriptionKey: @"startCapture timed out"}];
            } else if (startErr) {
                ok = NO;
                opErr = startErr;
            }
        }
        [filter release];
        [cfg release];
        [content release];
        if (!ok) {
            gg_set_err(err, opErr ? opErr.localizedDescription : @"stream setup failed");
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

void gg_stream_stop(uint32_t display_id) {
#if GG_HAVE_SCK
    if (@available(macOS 14.0, *)) {
        NSLock *lock = gg_lock();
        [lock lock];
        GGStreamEntry *entry = [gg_streams[@(display_id)] retain];
        [gg_streams removeObjectForKey:@(display_id)];
        [lock unlock];
        if (!entry) return;
        dispatch_semaphore_t sem = dispatch_semaphore_create(0);
        [entry.stream stopCaptureWithCompletionHandler:^(NSError *e) {
            dispatch_semaphore_signal(sem);
        }];
        dispatch_semaphore_wait(sem, dispatch_time(DISPATCH_TIME_NOW, 2 * NSEC_PER_SEC));
        [entry release];
    }
#else
    (void)display_id;
#endif
}

uint8_t *gg_capture_display(uint32_t display_id, int max_edge, int show_cursor, const char *backend,
                            int *out_w, int *out_h, int *out_stride, char **err) {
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

static void gg_ax_walk(AXUIElementRef el, int depth, int max_depth, int max_nodes, int child_cap,
                       double deadline, NSMutableArray *els, int *nodes, NSString **truncated,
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
        [els addObject:@{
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
        gg_ax_walk(kid, depth + 1, max_depth, max_nodes, child_cap, deadline, els, nodes, truncated, path);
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

// gg_ax_walk_app walks one process and returns the result dictionary, or
// nil when the process has no accessibility element.
static NSDictionary *gg_ax_walk_app(pid_t pid, int max_depth, int max_nodes, int budget_ms, int child_cap) {
    NSRunningApplication *info = [NSRunningApplication runningApplicationWithProcessIdentifier:pid];
    AXUIElementRef app = AXUIElementCreateApplication(pid);
    if (!app) {
        return nil;
    }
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
                            gg_ax_walk(menu, 0, max_depth, max_nodes, child_cap, deadline, els, &nodes, &truncated, mpath);
                        }
                    }
                    CFRelease(menus);
                }
                CFRelease(items);
            }
        }
        CFRelease(mbar);
    }

    gg_ax_walk(app, 0, max_depth, max_nodes, child_cap, deadline, els, &nodes, &truncated, @"");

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
    CFRelease(app);
        return out;
}

char *gg_ax_tree(int max_depth, int max_nodes, int budget_ms, int child_cap) {
    @autoreleasepool {
        // The frontmost application is the first candidate. A process that
        // just died stays registered as frontmost until something else is
        // activated, and its tree is empty (seen live: after the browser of
        // the previous task was killed, every walk of the next one returned 0
        // elements for the window owner of the frontmost normal window).
        NSMutableArray *candidates = [NSMutableArray array];
        NSRunningApplication *front = [[NSWorkspace sharedWorkspace] frontmostApplication];
        if (front && !front.terminated) [candidates addObject:@(front.processIdentifier)];
        pid_t owner = gg_frontmost_window_owner();
        if (owner > 0 && ![candidates containsObject:@(owner)]) [candidates addObject:@(owner)];
        if (candidates.count == 0) {
            return strdup("{\"error\":\"no frontmost application\"}");
        }
        NSDictionary *out = nil;
        for (NSNumber *cand in candidates) {
            NSDictionary *res = gg_ax_walk_app(cand.intValue, max_depth, max_nodes, budget_ms, child_cap);
            if (!res) continue;
            out = res;
            if ([res[@"elements"] count] > 0) break;
        }
        if (!out) {
            return strdup("{\"error\":\"cannot create application element\"}");
        }
        NSData *json = [NSJSONSerialization dataWithJSONObject:out options:0 error:NULL];
        if (!json) return NULL;
        NSString *s = [[NSString alloc] initWithData:json encoding:NSUTF8StringEncoding];
        char *res = s ? strdup([s UTF8String]) : NULL;
        [s release];
        return res;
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
