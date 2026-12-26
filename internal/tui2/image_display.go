package tui2

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"fmt"
	"image"
	stddraw "image/draw"
	"image/png"
	"io"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"sync/atomic"

	ggimage "github.com/topcheer/ggcode/internal/image"
	"github.com/topcheer/ggcode/internal/safego"
	"github.com/topcheer/ggcode/internal/util"
	"github.com/topcheer/go-opentui/core"
	"github.com/topcheer/go-opentui/opentui"
	"github.com/topcheer/go-opentui/route"
	"github.com/topcheer/go-opentui/textutil"
	"github.com/topcheer/go-opentui/widgets"
	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
	_ "image/gif"
	_ "image/jpeg"
)

const (
	imageThumbRows    = 6
	imageThumbMaxCols = 20
	imageThumbMinCols = 4
	maxImageScanText  = 64 * 1024
	// imageCacheLimit caps decoded bitmaps (each can be tens of MB) and
	// imageEncodedLimit caps the PNG payloads kept for native image protocols.
	// Without a cap both maps grew for the lifetime of the session.
	// imageCacheBudget additionally bounds the decoded PIXELS kept across
	// entries (full bitmap + scaled thumbs + half-block cells): 64 entries of
	// Retina screenshots are 1-3 GB on terminals that keep bitmaps (every
	// non-native image protocol), so the LRU also evicts by bytes (#6162).
	imageCacheLimit   = 64
	imageEncodedLimit = 64
	// thumbCellPxW/thumbCellPxH are the assumed logical pixel size of a
	// terminal cell, doubled for HiDPI screens: a native thumbnail is
	// rendered at that resolution (capped at thumbMaxPx per side) so the
	// terminal scales a small, crisp picture instead of a full screenshot.
	thumbCellPxW = 16
	thumbCellPxH = 32
	thumbMaxPx   = 640
)

// imageCacheBudgetVar bounds the decoded pixels kept across cache entries
// (full bitmap + scaled thumbs + half-block cells): 64 entries of Retina
// screenshots are 1-3 GB on terminals that keep bitmaps (every non-native
// image protocol), so the LRU also evicts by bytes (#6162). A var so the
// budget test can lower it instead of allocating hundreds of MB of bitmaps.
var imageCacheBudgetVar int64 = 256 << 20

// imageCacheClock is a monotonic LRU clock. It only orders accesses within a
// single cache, so sharing it across shells is harmless.
var imageCacheClock atomic.Int64

func imageCacheTick() int64 { return imageCacheClock.Add(1) }

// imageDecodeSem bounds concurrent full-size decodes. Fast-scrolling a
// transcript full of Retina screenshots would otherwise start one ~20 MB
// decode per newly visible row at once and starve the UI thread of CPU.
var imageDecodeSem = make(chan struct{}, 2)

// ImageRef identifies an image shown in the transcript. Path-backed images
// render lazily from disk; embedded images (clipboard paste) carry Data.
type ImageRef struct {
	Path   string
	Label  string
	Source string // user | assistant | tool
	Data   []byte
	MIME   string
}

type imageCacheEntry struct {
	img    image.Image
	err    error
	thumbs map[string]*image.RGBA
	// thumbPNG holds PNG payloads downscaled to a thumbnail's pixel box
	// (keyed "WxH"): what native protocols get for transcript thumbnails,
	// so a frame that re-sends them writes kilobytes, not the full-size file.
	thumbPNG map[string][]byte
	// halfCells caches the per-cell colours of each thumbs bitmap, so a
	// half-block frame does not sample the bitmap again.
	halfCells map[string][]halfBlockCell
	// lastUsed orders entries for eviction; it is only read/written under
	// Shell.imageMu.
	lastUsed int64
}

// halfBlockCell is one rendered cell of a half-block thumbnail: the upper-half
// block glyph with the top pixel as foreground and the bottom as background.
type halfBlockCell struct {
	fg, bg core.Color
}

// imageDim is a cached pixel size read from an image header.
type imageDim struct {
	w, h int
}

type imagePreviewState struct {
	ref    ImageRef
	refs   []ImageRef
	index  int
	zoom   int
	rotate int
	dlg    *widgets.Dialog
	body   *core.Node
	canvas *core.Node
	hint   *widgets.Text
}

var (
	mdImageRE     = regexp.MustCompile("!\\[[^\\]]*\\]\\(([^)]+)\\)")
	htmlImageRE   = regexp.MustCompile("(?i)<img[^>]*\\bsrc\\s*=\\s*[\"']([^\"']+)[\"']")
	quotedImageRE = regexp.MustCompile("(?i)[\"'`]([^\"'`\\n]+\\.(?:png|jpe?g|gif|webp|bmp))[\"'`]")
	bareImageRE   = regexp.MustCompile("(?i)(?:[A-Za-z]:)?[^\\s\"'`<>|()\\[\\]]+\\.(?:png|jpe?g|gif|webp|bmp)")
)

// extractImageCandidates returns potential local image paths from assistant
// markdown, tool arguments/results, or plain text. Network URLs are ignored.
func extractImageCandidates(text string) []string {
	if !looksLikeImageText(text) {
		return nil
	}
	if len(text) > maxImageScanText {
		text = text[:maxImageScanText]
	}
	var out []string
	seen := map[string]bool{}
	add := func(raw string) {
		raw = cleanImageCandidate(raw)
		if raw == "" || seen[raw] {
			return
		}
		seen[raw] = true
		out = append(out, raw)
	}
	for _, m := range mdImageRE.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			add(m[1])
		}
	}
	for _, m := range htmlImageRE.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			add(m[1])
		}
	}
	for _, m := range quotedImageRE.FindAllStringSubmatch(text, -1) {
		if len(m) > 1 {
			add(m[1])
		}
	}
	for _, m := range bareImageRE.FindAllString(text, -1) {
		add(m)
	}
	return out
}

func looksLikeImageText(text string) bool {
	lower := strings.ToLower(text)
	for _, ext := range []string{".png", ".jpg", ".jpeg", ".gif", ".webp", ".bmp"} {
		if strings.Contains(lower, ext) {
			return true
		}
	}
	return strings.Contains(lower, "![") || strings.Contains(lower, "<img")
}

func cleanImageCandidate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "<") && strings.HasSuffix(raw, ">") {
		raw = strings.TrimSpace(raw[1 : len(raw)-1])
	}
	// Markdown image destinations may carry a title: path.png "title".
	if idx := strings.Index(raw, ` "`); idx > 0 {
		raw = raw[:idx]
	}
	raw = strings.Trim(raw, "\"'`")
	raw = strings.TrimRight(raw, ".,;:")
	raw = strings.TrimSpace(raw)
	if strings.Contains(raw, "://") || strings.HasPrefix(strings.ToLower(raw), "data:") {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(raw), "file://") {
		raw = raw[len("file://"):]
	}
	return raw
}

func (s *Shell) imageWorkingDir() string {
	if wd := strings.TrimSpace(s.info().WorkingDir); wd != "" {
		return wd
	}
	if wd, err := os.Getwd(); err == nil {
		return wd
	}
	return "."
}

func isImageMagicFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	var buf [16]byte
	n, _ := io.ReadFull(f, buf[:])
	if n <= 0 {
		return false
	}
	return ggimage.DetectMIME(buf[:n]) != ""
}

func (s *Shell) resolveImagePath(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(strings.ToLower(raw), "file://") {
		raw = raw[len("file://"):]
		if strings.HasPrefix(strings.ToLower(raw), "localhost/") {
			raw = raw[len("localhost"):]
		}
		if decoded, err := url.PathUnescape(raw); err == nil {
			raw = decoded
		}
	}
	if raw == "~" || strings.HasPrefix(raw, "~/") {
		if home := util.HomeDir(); home != "" {
			raw = filepath.Join(home, strings.TrimPrefix(raw, "~/"))
		}
	}
	if !filepath.IsAbs(raw) {
		raw = filepath.Join(s.imageWorkingDir(), raw)
	}
	abs, err := filepath.Abs(raw)
	if err != nil {
		return ""
	}
	st, err := os.Stat(abs)
	if err != nil || !st.Mode().IsRegular() || st.Size() <= 0 || st.Size() > ggimage.MaxSize {
		return ""
	}
	if !isImageMagicFile(abs) {
		return ""
	}
	return abs
}

type imageSeen struct {
	entryID  string
	label    string
	parentID string
}

// imageStemKey identifies the picture by directory + file name without the
// extension. A capture step often writes the screenshot and a converted copy
// of it (shot.sh /tmp/vm-5.png; sips -Z 1400 /tmp/vm-5.png --out /tmp/vm-5.jpg)
// in one tool call; the two files are the same picture in different encodings
// and sizes, so their content hashes differ and the byte-level dedup shows
// the thumbnail twice. The stem key lets attachDetectedImages fold the copy
// into a jump bar - but only within the same tool call (see there), so a later
// re-capture of the same file name still renders as the new picture it is.
func imageStemKey(ref ImageRef) string {
	if ref.Path == "" {
		return ""
	}
	dir := filepath.Dir(ref.Path)
	base := filepath.Base(ref.Path)
	stem := strings.TrimSuffix(base, filepath.Ext(base))
	if stem == "" {
		return ""
	}
	return "stem:" + strings.ToLower(filepath.Join(dir, stem))
}

func normalizeImageRef(ref ImageRef) ImageRef {
	if ref.Label == "" && ref.Path != "" {
		ref.Label = filepath.Base(ref.Path)
	}
	if ref.Label == "" {
		ref.Label = "image"
	}
	if ref.Source == "" {
		ref.Source = "image"
	}
	return ref
}

// imageContentKey returns a stable identity for the image bytes, not for the
// path/filename. Files are hashed once per size+mtime so the same picture under
// different names still dedupes.
func (s *Shell) imageContentKey(ref ImageRef) string {
	if len(ref.Data) > 0 {
		sum := sha1.Sum(ref.Data)
		return "data:" + hex.EncodeToString(sum[:])
	}
	if ref.Path == "" {
		return ""
	}
	ck := ref.cacheKey()
	if ck == "" {
		return ""
	}
	if h, ok := s.imageContentKeys[ck]; ok {
		return h
	}
	f, err := os.Open(ref.Path)
	if err != nil {
		return ref.identity()
	}
	data, err := io.ReadAll(io.LimitReader(f, ggimage.MaxSize+1))
	f.Close()
	if err != nil || len(data) == 0 || len(data) > ggimage.MaxSize {
		return ref.identity()
	}
	sum := sha1.Sum(data)
	h := "data:" + hex.EncodeToString(sum[:])
	if s.imageContentKeys == nil {
		s.imageContentKeys = map[string]string{}
	}
	s.imageContentKeys[ck] = h
	return h
}

func (s *Shell) detectImagesInEntry(e *Entry, live bool) {
	if e == nil {
		return
	}
	var text, source string
	switch e.Kind {
	case EntryAssistant:
		text, source = e.Text, "assistant"
	case EntryTool:
		text, source = e.Tool.Args+"\n"+e.Tool.Result, "tool"
	default:
		return
	}
	candidates := extractImageCandidates(text)
	if len(candidates) == 0 {
		return
	}
	if e.imageScanSeen == nil {
		e.imageScanSeen = make(map[string]bool)
	}
	var refs []ImageRef
	for idx, cand := range candidates {
		key := fmt.Sprintf("%d\x00%s", idx, cand)
		if e.imageScanSeen[key] {
			continue
		}
		path := s.resolveImagePath(cand)
		if path == "" {
			continue
		}
		e.imageScanSeen[key] = true
		refs = append(refs, ImageRef{Path: path, Label: filepath.Base(path), Source: source})
	}
	if len(refs) > 0 {
		s.attachDetectedImages(e, refs, live)
	}
}

func (s *Shell) detectImagesInEntries(from, to int, live bool) {
	if from < 0 {
		from = 0
	}
	if to > len(s.entries) {
		to = len(s.entries)
	}
	if from >= to {
		return
	}
	// Snapshot targets: inserting image rows shifts later slice indices.
	targets := append([]*Entry(nil), s.entries[from:to]...)
	for _, e := range targets {
		s.detectImagesInEntry(e, live)
	}
}

func (s *Shell) appendImageRefsForAttachments(parent *Entry, imgs []attachedImage) {
	if parent == nil || len(imgs) == 0 {
		return
	}
	refs := make([]ImageRef, 0, len(imgs))
	for _, img := range imgs {
		refs = append(refs, ImageRef{
			Path:   img.sourcePath,
			Label:  img.filename,
			Source: "user",
			Data:   img.img.Data,
			MIME:   img.img.MIME,
		})
	}
	s.attachDetectedImages(parent, refs, true)
}

// attachDetectedImages inserts image or duplicate-reminder entries directly
// after parent, so transcripts stay in context order. Identical image content
// (even under a different filename) renders once: later occurrences become
// compact jump bars pointing at the first rendered entry. Two files with the
// same name stem in the same directory (vm-5.png and the vm-5.jpg a sips call
// made from it) detected in the SAME parent entry are also one picture: the
// second becomes a jump bar. Across different parent entries the stem is not
// consulted, because a later capture legitimately overwrites the same file
// name with a new picture that must be shown.
func (s *Shell) attachDetectedImages(parent *Entry, refs []ImageRef, live bool) {
	if parent == nil || len(refs) == 0 {
		return
	}
	if s.seenImages == nil {
		s.seenImages = map[string]imageSeen{}
	}
	add := make([]*Entry, 0, len(refs))
	for _, ref := range refs {
		ref = normalizeImageRef(ref)
		key := s.imageContentKey(ref)
		if key != "" {
			if seen, ok := s.seenImages[key]; ok && seen.entryID != "" {
				add = append(add, s.newImageAlias(parent, ref, seen))
				continue
			}
		}
		stem := imageStemKey(ref)
		if stem != "" {
			if seen, ok := s.seenImages[stem]; ok && seen.entryID != "" && seen.parentID == parent.ID {
				add = append(add, s.newImageAlias(parent, ref, seen))
				continue
			}
		}
		e := &Entry{
			ID:            s.newEntryID(),
			Kind:          EntryImage,
			Image:         ref,
			ImageParentID: parent.ID,
			Done:          true,
		}
		if key != "" {
			s.seenImages[key] = imageSeen{entryID: e.ID, label: ref.Label, parentID: parent.ID}
		}
		if stem != "" {
			s.seenImages[stem] = imageSeen{entryID: e.ID, label: ref.Label, parentID: parent.ID}
		}
		add = append(add, e)
	}
	if len(add) == 0 {
		return
	}
	s.insertEntriesAfter(parent, add, live)
}

// newImageAlias builds the compact "SAME IMAGE ... click to jump" row that
// points at the entry that rendered the picture first.
func (s *Shell) newImageAlias(parent *Entry, ref ImageRef, seen imageSeen) *Entry {
	return &Entry{
		ID:               s.newEntryID(),
		Kind:             EntryImageAlias,
		Image:            ref,
		ImageAnchorID:    seen.entryID,
		ImageAnchorLabel: seen.label,
		ImageParentID:    parent.ID,
		Done:             true,
	}
}

func (s *Shell) newEntryID() string {
	id := fmt.Sprintf("entry-%d", s.nextEntryID)
	s.nextEntryID++
	return id
}

func (s *Shell) insertEntriesAfter(parent *Entry, add []*Entry, live bool) {
	if parent == nil || len(add) == 0 {
		return
	}
	idx := s.entryIndex(parent)
	if idx < 0 {
		return
	}
	pos := idx + 1
	for pos < len(s.entries) && s.entries[pos].ImageParentID != "" && s.entries[pos].ImageParentID == parent.ID {
		pos++
	}
	oldLen := len(s.entries)
	s.entries = append(s.entries, make([]*Entry, len(add))...)
	copy(s.entries[pos+len(add):], s.entries[pos:oldLen])
	copy(s.entries[pos:], add)
	if !live {
		return
	}
	s.updateTranscriptVisibility()
	s.list.SetCount(len(s.entries))
	for i := len(s.entries) - 1; i >= pos; i-- {
		s.list.Refresh(i)
	}
}

func (s *Shell) jumpToImageAnchor(e *Entry) {
	if e == nil {
		return
	}
	idx := -1
	if e.ImageAnchorID != "" {
		for i, cur := range s.entries {
			if cur.ID == e.ImageAnchorID {
				idx = i
				break
			}
		}
	}
	if idx < 0 {
		// Anchor vanished (for example after a transcript clear); show the
		// image itself instead of leaving the click inert.
		s.OpenImagePreview(e.Image)
		return
	}
	for _, cur := range s.entries {
		if cur.Highlighted {
			cur.Highlighted = false
			s.refreshEntry(cur)
		}
	}
	target := s.entries[idx]
	target.Highlighted = true
	s.refreshEntry(target)
	s.list.ScrollToIndex(idx)
	label := target.Image.Label
	if label == "" {
		label = "image"
	}
	s.SetStatus("Jumped to image: " + label)
}

func (r ImageRef) identity() string {
	if r.Path != "" {
		return "path:" + r.Path
	}
	if len(r.Data) == 0 {
		return ""
	}
	h := sha1.Sum(r.Data)
	return "data:" + hex.EncodeToString(h[:])
}

func (r ImageRef) cacheKey() string {
	if r.Path != "" {
		if st, err := os.Stat(r.Path); err == nil {
			return fmt.Sprintf("path:%s:%d:%d", r.Path, st.Size(), st.ModTime().UnixNano())
		}
		return "path:" + r.Path
	}
	if len(r.Data) == 0 {
		return ""
	}
	h := sha1.Sum(r.Data)
	return fmt.Sprintf("data:%s:%d:%s", r.MIME, len(r.Data), hex.EncodeToString(h[:]))
}

func decodeImageRef(ref ImageRef) (image.Image, error) {
	data := ref.Data
	if len(data) == 0 {
		if ref.Path == "" {
			return nil, fmt.Errorf("image has no path or data")
		}
		f, err := os.Open(ref.Path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, ggimage.MaxSize+1))
		if err != nil {
			return nil, err
		}
		if len(data) > ggimage.MaxSize {
			return nil, fmt.Errorf("image exceeds %d bytes", ggimage.MaxSize)
		}
	}
	// Vetted decode: stdlib image.Decode allocates the full bitmap from the
	// header, and this input is often a path merely mentioned in transcript
	// text (no ggimage.Decode on the way in), so the pixel budget applies here.
	img, err := ggimage.DecodeVerified(data)
	if err != nil {
		return nil, err
	}
	return img, nil
}

// imageCachePut stores a decoded image and evicts the least recently used
// entries beyond imageCacheLimit. Safe to call from any goroutine; the cache
// is guarded by Shell.imageMu. Thumbnail payloads made for the key survive
// the re-decode that follows a terminal resize or a released bitmap.
func (s *Shell) imageCachePut(key string, img image.Image, err error) {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if s.imageCache == nil {
		s.imageCache = map[string]*imageCacheEntry{}
	}
	entry := &imageCacheEntry{
		img: img, err: err, thumbs: map[string]*image.RGBA{}, lastUsed: imageCacheTick(),
	}
	if prev := s.imageCache[key]; prev != nil {
		entry.thumbPNG = prev.thumbPNG
	}
	s.imageCache[key] = entry
	s.evictImageCacheLocked(imageCacheLimit)
}

// evictImageCacheLocked drops least-recently-used decoded bitmaps until at
// most limit entries remain and their decoded pixels fit imageCacheBudget.
// One entry always survives: the one being rendered. The caller must hold
// Shell.imageMu.
func (s *Shell) evictImageCacheLocked(limit int) {
	budget := atomic.LoadInt64(&imageCacheBudgetVar)
	for len(s.imageCache) > 1 && (len(s.imageCache) > limit || s.imageCacheBytesLocked() > budget) {
		oldestKey := ""
		var oldest int64
		for k, v := range s.imageCache {
			if oldestKey == "" || v.lastUsed < oldest {
				oldestKey, oldest = k, v.lastUsed
			}
		}
		if oldestKey == "" {
			return
		}
		delete(s.imageCache, oldestKey)
		// The encoded payload is only useful while the bitmap is cached.
		s.imageEncodedDeleteLocked(oldestKey)
	}
}

// imageCacheBytesLocked sums the decoded pixels held by the cache. The
// caller must hold Shell.imageMu.
func (s *Shell) imageCacheBytesLocked() int64 {
	var n int64
	for _, c := range s.imageCache {
		n += c.sizeBytes()
	}
	return n
}

// imageCacheBudget is the decoded-pixel budget of the image cache.
func imageCacheBudget() int64 { return atomic.LoadInt64(&imageCacheBudgetVar) }

// setImageCacheBudget overrides the decoded-pixel budget (tests).
func setImageCacheBudget(b int64) func() {
	prev := atomic.SwapInt64(&imageCacheBudgetVar, b)
	return func() { atomic.StoreInt64(&imageCacheBudgetVar, prev) }
}

// ImageCacheStats reports the image caches for /mem: decoded entry count and
// the decoded bytes they pin (bitmap + thumbs + half-block cells + thumbnail
// PNGs), plus the encoded payload bytes kept for native image protocols
// (imageEncoded, bounded by imageEncodedLimit only - not by the budget).
func (s *Shell) ImageCacheStats() (entries int, decoded int64, encoded int64) {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	for _, p := range s.imageEncoded {
		encoded += int64(len(p))
	}
	return len(s.imageCache), s.imageCacheBytesLocked(), encoded
}

var halfBlockCellBytes = int64(reflect.TypeOf(halfBlockCell{}).Size())

// sizeBytes estimates the memory an entry pins: the full bitmap (the decoder's
// own buffers where the type names them, else 4 bytes per pixel), the scaled
// thumbs, the half-block cell caches and the encoded thumbnail payloads.
func (c *imageCacheEntry) sizeBytes() int64 {
	var n int64
	if c.img != nil {
		switch im := c.img.(type) {
		case *image.RGBA:
			n += int64(len(im.Pix))
		case *image.NRGBA:
			n += int64(len(im.Pix))
		case *image.RGBA64:
			n += int64(len(im.Pix))
		case *image.NRGBA64:
			n += int64(len(im.Pix))
		case *image.YCbCr:
			n += int64(len(im.Y)) + int64(len(im.Cb)) + int64(len(im.Cr))
		default:
			r := c.img.Bounds()
			n += int64(r.Dx()) * int64(r.Dy()) * 4
		}
	}
	for _, t := range c.thumbs {
		if t != nil {
			n += int64(len(t.Pix))
		}
	}
	for _, cells := range c.halfCells {
		n += int64(len(cells)) * halfBlockCellBytes
	}
	for _, p := range c.thumbPNG {
		n += int64(len(p))
	}
	return n
}

// imageCacheTouchLocked marks key as recently used. The caller must hold
// Shell.imageMu.
func (s *Shell) imageCacheTouchLocked(key string) {
	if c := s.imageCache[key]; c != nil {
		c.lastUsed = imageCacheTick()
	}
}

// imageEncodedInsertion records when each encoded payload was stored. Native
// protocol images never enter imageCache, so this is the only recency
// information available for them. Entries are dropped together with the
// payload, which keeps the map bounded by imageEncodedLimit per live shell.
// It is package level because Shell's field set is fixed, and has its own
// mutex because each Shell owns an independent imageMu.
var (
	imageEncodedInsertionMu sync.Mutex
	imageEncodedInsertion   = map[string]int64{}
)

func imageEncodedInsertionPut(key string, at int64) {
	imageEncodedInsertionMu.Lock()
	imageEncodedInsertion[key] = at
	imageEncodedInsertionMu.Unlock()
}

func imageEncodedInsertionGet(key string) int64 {
	imageEncodedInsertionMu.Lock()
	defer imageEncodedInsertionMu.Unlock()
	return imageEncodedInsertion[key]
}

func imageEncodedInsertionForget(key string) {
	imageEncodedInsertionMu.Lock()
	delete(imageEncodedInsertion, key)
	imageEncodedInsertionMu.Unlock()
}

// imageEncodedDeleteLocked drops an encoded payload and its bookkeeping. The
// caller must hold Shell.imageMu.
func (s *Shell) imageEncodedDeleteLocked(key string) {
	delete(s.imageEncoded, key)
	delete(s.imageEncodedFailed, key)
	imageEncodedInsertionForget(key)
}

// imageEncodedPutLocked stores an encoded payload and evicts the oldest
// entries beyond imageEncodedLimit. The caller must hold Shell.imageMu.
func (s *Shell) imageEncodedPutLocked(key string, data []byte) {
	if s.imageEncoded == nil {
		s.imageEncoded = map[string][]byte{}
	}
	s.imageEncoded[key] = data
	imageEncodedInsertionPut(key, imageCacheTick())
	s.evictImageEncodedLocked(imageEncodedLimit)
}

// evictImageEncodedLocked drops encoded payloads beyond limit, oldest first.
// Payloads that also have a decoded bitmap are ordered by that bitmap's last
// use; native-protocol payloads fall back to their insertion time. The caller
// must hold Shell.imageMu.
func (s *Shell) evictImageEncodedLocked(limit int) {
	for len(s.imageEncoded) > limit {
		oldestKey := ""
		var oldest int64
		for k := range s.imageEncoded {
			last := imageEncodedInsertionGet(k)
			if c := s.imageCache[k]; c != nil {
				last = c.lastUsed
			}
			if oldestKey == "" || last < oldest {
				oldestKey, oldest = k, last
			}
		}
		if oldestKey == "" {
			return
		}
		s.imageEncodedDeleteLocked(oldestKey)
	}
}

// imageForRefKey returns a decoded image, loading it asynchronously if needed.
// key is ref.cacheKey() computed once by the caller (it stats the file).
// failed is true when a previous decode failed.
func (s *Shell) imageForRefKey(ref ImageRef, key string) (img image.Image, failed bool) {
	if key == "" {
		return nil, true
	}
	s.imageMu.Lock()
	if c := s.imageCache[key]; c != nil && (c.img != nil || c.err != nil) {
		c.lastUsed = imageCacheTick()
		s.imageMu.Unlock()
		return c.img, c.err != nil
	}
	// Not decoded yet, or the bitmap was released after its thumbnails were
	// made (see releaseBitmapIfNative): decode once, asynchronously.
	loading := s.imageLoading[key]
	if !loading {
		if s.imageLoading == nil {
			s.imageLoading = map[string]bool{}
		}
		s.imageLoading[key] = true
	}
	s.imageMu.Unlock()
	if loading {
		return nil, false
	}
	safego.Go("tui2-image-decode", func() {
		imageDecodeSem <- struct{}{}
		img, err := decodeImageRef(ref)
		<-imageDecodeSem
		s.ui(func() {
			s.imageCachePut(key, img, err)
			s.imageMu.Lock()
			delete(s.imageLoading, key)
			s.imageMu.Unlock()
			s.app.RequestRender()
		})
	})
	return nil, false
}

func fitImageSize(sw, sh, boxW, boxH int) (int, int) {
	if sw <= 0 || sh <= 0 || boxW <= 0 || boxH <= 0 {
		return 0, 0
	}
	w := boxW
	h := sh * w / sw
	if h > boxH {
		h = boxH
		w = sw * h / sh
	}
	if w < 1 {
		w = 1
	}
	if h < 1 {
		h = 1
	}
	if w > boxW {
		w = boxW
	}
	if h > boxH {
		h = boxH
	}
	return w, h
}

// cacheEntryTouch returns the cache entry for key and marks it recently used.
func (s *Shell) cacheEntryTouch(key string) *imageCacheEntry {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	c := s.imageCache[key]
	if c != nil {
		c.lastUsed = imageCacheTick()
	}
	return c
}

// scaledImageKey returns ref's bitmap scaled to w x h, computing it once per
// size. key is the entry's cache key (see imageForRefKey).
func (s *Shell) scaledImageKey(key string, w, h int) *image.RGBA {
	if w <= 0 || h <= 0 {
		return nil
	}
	c := s.cacheEntryTouch(key)
	if c == nil || c.img == nil {
		return nil
	}
	tkey := fmt.Sprintf("%dx%d", w, h)
	if t := s.thumbBitmapGet(c, tkey); t != nil {
		return t
	}
	dst := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(dst, dst.Bounds(), c.img, c.img.Bounds(), xdraw.Over, nil)
	return s.thumbBitmapPut(c, tkey, dst)
}

func (s *Shell) thumbBitmapGet(c *imageCacheEntry, tkey string) *image.RGBA {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	return c.thumbs[tkey]
}

// thumbBitmapPut keeps dst for tkey unless another caller stored one first.
func (s *Shell) thumbBitmapPut(c *imageCacheEntry, tkey string, dst *image.RGBA) *image.RGBA {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if c.thumbs == nil {
		c.thumbs = map[string]*image.RGBA{}
	}
	if t := c.thumbs[tkey]; t != nil {
		return t
	}
	c.thumbs[tkey] = dst
	return dst
}

func pixelRGB(c image.Image, x, y int) (uint8, uint8, uint8) {
	if x < 0 || y < 0 || x >= c.Bounds().Dx() || y >= c.Bounds().Dy() {
		return 0, 0, 0
	}
	r, g, b, a := c.At(x, y).RGBA()
	if a == 0 {
		return 0, 0, 0
	}
	return uint8(r >> 8), uint8(g >> 8), uint8(b >> 8)
}

// halfBlockCellsKey returns the per-cell colours of the scaled thumbnail, so
// a half-block frame does not sample the bitmap again. The cells are stored
// on the cache entry together with the bitmap they were made from.
func (s *Shell) halfBlockCellsKey(key, tkey string, scaled *image.RGBA) []halfBlockCell {
	if c := s.cacheEntryTouch(key); c != nil {
		if cells := s.halfCellsGet(c, tkey); cells != nil {
			return cells
		}
	}
	tw, th := scaled.Bounds().Dx(), scaled.Bounds().Dy()
	pairs := int(math.Ceil(float64(th) / 2))
	cells := make([]halfBlockCell, 0, tw*pairs)
	for row := 0; row < pairs; row++ {
		for x := 0; x < tw; x++ {
			tr, tg, tb := pixelRGB(scaled, x, row*2)
			br, bg, bb := tr, tg, tb
			if row*2+1 < th {
				br, bg, bb = pixelRGB(scaled, x, row*2+1)
			}
			cells = append(cells, halfBlockCell{fg: core.RGB(tr, tg, tb), bg: core.RGB(br, bg, bb)})
		}
	}
	if c := s.cacheEntryTouch(key); c != nil {
		cells = s.halfCellsPut(c, tkey, cells)
	}
	return cells
}

func (s *Shell) halfCellsGet(c *imageCacheEntry, tkey string) []halfBlockCell {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	return c.halfCells[tkey]
}

// halfCellsPut keeps cells for tkey unless another caller stored some first.
func (s *Shell) halfCellsPut(c *imageCacheEntry, tkey string, cells []halfBlockCell) []halfBlockCell {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if c.halfCells == nil {
		c.halfCells = map[string][]halfBlockCell{}
	}
	if prev := c.halfCells[tkey]; prev != nil {
		return prev
	}
	c.halfCells[tkey] = cells
	return cells
}

// drawHalfBlockImage renders ref fitted into bounds using upper-half-block
// cells (two vertical pixels per terminal cell). It is the universal fallback
// that works without Kitty/Sixel support. key is ref.cacheKey() computed once
// by the caller; every cache lookup on the frame path uses it.
func (s *Shell) drawHalfBlockImage(ctx *core.DrawContext, bounds core.Rect, ref ImageRef, key string) {
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	img, failed := s.imageForRefKey(ref, key)
	if img == nil {
		msg := "loading image\u2026"
		if failed {
			msg = "image unavailable"
		}
		ctx.Text(bounds.X, bounds.Y, msg, core.Style{Fg: s.theme.Muted, Bg: s.theme.Bg}, "")
		return
	}
	tw, th := fitImageSize(img.Bounds().Dx(), img.Bounds().Dy(), bounds.W, bounds.H*2)
	if tw == 0 || th == 0 {
		return
	}
	scaled := s.scaledImageKey(key, tw, th)
	if scaled == nil {
		return
	}
	cells := s.halfBlockCellsKey(key, fmt.Sprintf("%dx%d", tw, th), scaled)
	// Thumbnails are small, left-aligned attachments: do not center them
	// inside the row (their bounds are already aspect-sized at build time).
	style := core.Style{}
	for i := 0; i < len(cells); i++ {
		row := i / tw
		if row >= bounds.H {
			break
		}
		style.Fg = cells[i].fg
		style.Bg = cells[i].bg
		ctx.Text(bounds.X+i%tw, bounds.Y+row, "\u2580", style, "")
	}
}

// nativePayload returns the full-size encoded payload of ref for native image
// protocols (the fullscreen preview), loading it asynchronously if needed.
// key is ref.cacheKey() computed once by the caller.
func (s *Shell) nativePayload(ref ImageRef, key string) ([]byte, bool) {
	if key == "" {
		return nil, true
	}
	s.imageMu.Lock()
	if b, ok := s.imageEncoded[key]; ok {
		// Keep the payload's recency in sync with the decoded bitmap so the
		// encoded cache evicts what the user stopped looking at.
		s.imageCacheTouchLocked(key)
		s.imageMu.Unlock()
		return b, false
	}
	if s.imageEncodedFailed[key] {
		s.imageMu.Unlock()
		return nil, true
	}
	if s.imageEncodedLoad == nil {
		s.imageEncodedLoad = map[string]bool{}
	}
	if s.imageEncodedLoad[key] {
		s.imageMu.Unlock()
		return nil, false
	}
	s.imageEncodedLoad[key] = true
	s.imageMu.Unlock()
	safego.Go("tui2-image-encode", func() {
		data, err := encodeNativeImage(ref)
		s.ui(func() {
			s.imageMu.Lock()
			if s.imageEncodedFailed == nil {
				s.imageEncodedFailed = map[string]bool{}
			}
			if err != nil {
				s.imageEncodedFailed[key] = true
			} else {
				s.imageEncodedPutLocked(key, data)
			}
			delete(s.imageEncodedLoad, key)
			s.imageMu.Unlock()
			if s.app != nil {
				s.app.RequestRender()
			}
		})
	})
	return nil, false
}

func encodeNativeImage(ref ImageRef) ([]byte, error) {
	data := ref.Data
	if len(data) == 0 {
		if ref.Path == "" {
			return nil, fmt.Errorf("image has no path or data")
		}
		f, err := os.Open(ref.Path)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		data, err = io.ReadAll(io.LimitReader(f, ggimage.MaxSize+1))
		if err != nil {
			return nil, err
		}
		if len(data) > ggimage.MaxSize {
			return nil, fmt.Errorf("image exceeds %d bytes", ggimage.MaxSize)
		}
	}
	if ggimage.DetectMIME(data) == ggimage.MIMEPNG {
		return data, nil
	}
	img, err := ggimage.DecodeVerified(data)
	if err != nil {
		return nil, err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// thumbPixelBox is the pixel size a cols x rows cell thumbnail is rendered
// at: the assumed cell size doubled for HiDPI screens, capped per side.
func thumbPixelBox(cols, rows int) (int, int) {
	w, h := max(cols, 1)*thumbCellPxW, max(rows, 1)*thumbCellPxH
	if w > thumbMaxPx {
		h = max(h*thumbMaxPx/w, 1)
		w = thumbMaxPx
	}
	if h > thumbMaxPx {
		w = max(w*thumbMaxPx/h, 1)
		h = thumbMaxPx
	}
	return w, h
}

// encodeThumbPNG scales img to fit a pxW x pxH box (aspect kept) and returns
// it as an opaque PNG, which compresses far better than an RGBA one.
func encodeThumbPNG(img image.Image, pxW, pxH int) []byte {
	w, h := fitImageSize(img.Bounds().Dx(), img.Bounds().Dy(), pxW, pxH)
	if w <= 0 || h <= 0 {
		return nil
	}
	scaled := image.NewRGBA(image.Rect(0, 0, w, h))
	xdraw.BiLinear.Scale(scaled, scaled.Bounds(), img, img.Bounds(), xdraw.Over, nil)
	opaque := image.NewNRGBA(image.Rect(0, 0, w, h))
	stddraw.Draw(opaque, opaque.Bounds(), scaled, scaled.Bounds().Min, stddraw.Src)
	var buf bytes.Buffer
	if err := png.Encode(&buf, opaque); err != nil {
		return nil
	}
	return buf.Bytes()
}

// nativeThumbPNG returns the PNG of ref downscaled to the pixel box of a
// cols x rows cell thumbnail, computing it off the UI thread once per size.
// Native protocols get this for transcript thumbnails, so a frame that
// re-sends them (scrolling moves every placement) writes kilobytes instead
// of the full-size file; the fullscreen preview keeps the full payload.
func (s *Shell) nativeThumbPNG(ref ImageRef, key string, cols, rows int) ([]byte, bool) {
	if key == "" {
		return nil, true
	}
	pxW, pxH := thumbPixelBox(cols, rows)
	tkey := fmt.Sprintf("%dx%d", pxW, pxH)
	c := s.cacheEntryTouch(key)
	if c != nil && c.err != nil {
		return nil, true
	}
	if c != nil {
		if data := s.thumbPNGGet(c, tkey); data != nil {
			// An empty payload is the sentinel of an earlier encode failure.
			return data, len(data) == 0
		}
	}
	if c == nil || c.img == nil {
		// Decode first (asynchronously, once); the next frame asks again.
		s.imageForRefKey(ref, key)
		return nil, false
	}
	if !s.thumbPNGLoadingBegin(key, tkey) {
		return nil, false
	}
	img := c.img
	safego.Go("tui2-image-thumb", func() {
		data := encodeThumbPNG(img, pxW, pxH)
		s.ui(func() {
			s.thumbPNGLoadingEnd(key, tkey)
			if c2 := s.cacheEntryTouch(key); c2 != nil && c2.img == img {
				s.thumbPNGPut(c2, tkey, data)
				s.releaseBitmapIfNative(key, img)
			}
			if s.app != nil {
				s.app.RequestRender()
			}
		})
	})
	return nil, false
}

// releaseBitmapIfNative drops the full-size bitmap once its thumbnail payload
// exists: native protocols only send encoded thumbnails, and a Retina
// screenshot decodes to ~20 MB per image. A resize that needs another size
// simply decodes again (asynchronously).
func (s *Shell) releaseBitmapIfNative(key string, img image.Image) {
	if !s.imageProtocol.Native() {
		return
	}
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if c := s.imageCache[key]; c != nil && c.img == img {
		c.img = nil
		c.thumbs = nil
		c.halfCells = nil
	}
}

func (s *Shell) thumbPNGGet(c *imageCacheEntry, tkey string) []byte {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	return c.thumbPNG[tkey]
}

// thumbPNGPut keeps data for tkey unless another caller stored one first.
// A nil payload is stored empty as the sentinel of an encode failure, so a
// broken image is reported once instead of being retried every frame.
func (s *Shell) thumbPNGPut(c *imageCacheEntry, tkey string, data []byte) {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if data == nil {
		data = []byte{}
	}
	if c.thumbPNG == nil {
		c.thumbPNG = map[string][]byte{}
	}
	if c.thumbPNG[tkey] == nil {
		c.thumbPNG[tkey] = data
	}
}

// thumbPNGLoadingBegin marks the thumbnail as being generated; it reports
// false when another goroutine is already doing it.
func (s *Shell) thumbPNGLoadingBegin(key, tkey string) bool {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if s.imageThumbLoading == nil {
		s.imageThumbLoading = map[string]bool{}
	}
	lkey := key + "/" + tkey
	if s.imageThumbLoading[lkey] {
		return false
	}
	s.imageThumbLoading[lkey] = true
	return true
}

func (s *Shell) thumbPNGLoadingEnd(key, tkey string) {
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	delete(s.imageThumbLoading, key+"/"+tkey)
}

func (s *Shell) imageEntryNode(id string, ref ImageRef, rows int) *core.Node {
	// The cache key stats the file; compute it once per node, not per frame.
	key := ref.cacheKey()
	if s.imageProtocol.Native() {
		img := widgets.NewImage(id+".native", widgets.ImageOptions{
			Fit:   core.ImageFitContain,
			Alt:   ref.Label,
			Style: core.Style{Fg: s.theme.Muted, Bg: s.theme.Bg},
		})
		node := img.Node
		var cols, thumbRows int
		if rows > 0 {
			cols, thumbRows = s.thumbCellSizeKey(key, ref, rows)
			node.Style.Width = core.Px(cols)
			node.Style.Height = core.Px(thumbRows)
		} else {
			node.Style.Width = core.Percent(100)
			node.Style.FlexGrow = 1
			node.Style.MinHeight = core.Px(1)
		}
		node.AcceptsMouse = false
		origDraw := node.DrawFunc
		node.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
			// Native images are composited above the cell grid, so a
			// background thumbnail would paint on top of an open modal.
			// Suppress any image node that is not inside the active layer.
			if s.nativeImageCoveredByModal(n) {
				return
			}
			var data []byte
			var failed bool
			if rows > 0 {
				data, failed = s.nativeThumbPNG(ref, key, cols, thumbRows)
			} else {
				data, failed = s.nativePayload(ref, key)
			}
			if len(data) > 0 {
				img.Data = data
				if origDraw != nil {
					// Native image draws are flushed outside the cell buffer,
					// so respect the parent clip ourselves. Otherwise a
					// partially scrolled thumbnail writes a Kitty placement
					// past the transcript viewport and corrupts the screen.
					if ctx != nil && ctx.Clip.W > 0 && ctx.Clip.H > 0 {
						clipped := n.Bounds.Intersect(ctx.Clip)
						if clipped.W <= 0 || clipped.H <= 0 {
							return
						}
						if s.stickyScreen != nil {
							s.frameNativeRects = append(s.frameNativeRects, clipped)
						}
						saved := n.Bounds
						n.Bounds = clipped
						origDraw(n, ctx)
						n.Bounds = saved
						return
					}
					origDraw(n, ctx)
				}
				return
			}
			msg := "loading image\u2026"
			if failed {
				msg = "image unavailable"
			}
			ctx.Text(n.Bounds.X, n.Bounds.Y, textutil.Truncate(msg, max(0, n.Bounds.W), "\u2026"), core.Style{Fg: s.theme.Muted, Bg: s.theme.Bg}, "")
		}
		return node
	}
	node := core.NewNode(id)
	if rows > 0 {
		cols, h := s.thumbCellSizeKey(key, ref, rows)
		node.Style.Width = core.Px(cols)
		node.Style.Height = core.Px(h)
	} else {
		node.Style.Width = core.Percent(100)
		node.Style.FlexGrow = 1
		node.Style.MinHeight = core.Px(1)
	}
	node.AcceptsMouse = false
	node.DrawFunc = func(n *core.Node, ctx *core.DrawContext) {
		ctx.Fill(n.Bounds, core.Style{Bg: s.theme.Bg})
		s.drawHalfBlockImage(ctx, n.Bounds, ref, key)
	}
	return node
}

// nativeImageCoveredByModal reports whether n lives outside the topmost modal
// layer while a modal is open. Root-level native images must not be flushed
// in that state because Kitty/iTerm2 placements render above the dialog cells.
func (s *Shell) nativeImageCoveredByModal(n *core.Node) bool {
	top := s.liveTopLayer()
	if top == nil || top.Node == nil {
		return false
	}
	for cur := n; cur != nil; cur = cur.ParentNode {
		if cur == top.Node {
			return false
		}
	}
	return true
}

func imageRefDimensions(ref ImageRef) (int, int, bool) {
	var r io.Reader
	if len(ref.Data) > 0 {
		r = bytes.NewReader(ref.Data)
	} else if ref.Path != "" {
		f, err := os.Open(ref.Path)
		if err != nil {
			return 0, 0, false
		}
		defer f.Close()
		r = f
	} else {
		return 0, 0, false
	}
	cfg, _, err := image.DecodeConfig(r)
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 {
		return 0, 0, false
	}
	return cfg.Width, cfg.Height, true
}

// imageDimensions returns ref's pixel size read from its header alone, cached
// per cache key: row building and height measurement ask for it every time a
// row scrolls back into view, and a stat plus header parse is wasted work.
func (s *Shell) imageDimensions(key string, ref ImageRef) (int, int, bool) {
	if key == "" {
		return imageRefDimensions(ref)
	}
	s.imageMu.Lock()
	if d, ok := s.imageDims[key]; ok {
		s.imageMu.Unlock()
		return d.w, d.h, true
	}
	s.imageMu.Unlock()
	w, h, ok := imageRefDimensions(ref)
	if !ok {
		return 0, 0, false
	}
	s.imageMu.Lock()
	defer s.imageMu.Unlock()
	if s.imageDims == nil {
		s.imageDims = map[string]imageDim{}
	}
	d := s.imageDims[key]
	if d == (imageDim{}) {
		d = imageDim{w: w, h: h}
		s.imageDims[key] = d
	}
	return d.w, d.h, true
}

// imageThumbCellSize picks a compact, aspect-correct cell box for an image
// thumbnail. Terminal cells are roughly twice as tall as wide, so
// cols/rows ≈ 2 * imageAspect. Thumbnails are capped at imageThumbMaxCols
// columns and maxRows rows; tall images shrink their width, wide images
// shrink their height.
func imageThumbCellSize(ref ImageRef, maxRows int) (cols, rows int) {
	w, h, ok := imageRefDimensions(ref)
	return thumbCellsFor(w, h, ok, maxRows)
}

// thumbCellSize is the cached variant of imageThumbCellSize: the header is
// parsed once per image (see imageDimensions).
func (s *Shell) thumbCellSize(ref ImageRef, maxRows int) (cols, rows int) {
	return s.thumbCellSizeKey(ref.cacheKey(), ref, maxRows)
}

// thumbCellSizeKey is thumbCellSize with a precomputed cache key.
func (s *Shell) thumbCellSizeKey(key string, ref ImageRef, maxRows int) (cols, rows int) {
	w, h, ok := s.imageDimensions(key, ref)
	return thumbCellsFor(w, h, ok, maxRows)
}

func thumbCellsFor(w, h int, ok bool, maxRows int) (cols, rows int) {
	if maxRows < 1 {
		maxRows = 1
	}
	if !ok || w <= 0 || h <= 0 {
		return imageThumbMaxCols, maxRows
	}
	cols = int(math.Round(float64(maxRows) * 2 * float64(w) / float64(h)))
	rows = maxRows
	if cols > imageThumbMaxCols {
		cols = imageThumbMaxCols
		rows = int(math.Round(float64(cols) * float64(h) / (2 * float64(w))))
		if rows < 1 {
			rows = 1
		}
	}
	if cols < imageThumbMinCols {
		cols = imageThumbMinCols
	}
	if rows > maxRows {
		rows = maxRows
	}
	return cols, rows
}

// OpenLatestImagePreview opens the newest transcript image (or pending
// attachment) without requiring a mouse click. It is bound to Alt+I and is
// safe to call when no image exists.
func (s *Shell) OpenLatestImagePreview() {
	if s.imagePreview != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	for i := len(s.entries) - 1; i >= 0; i-- {
		e := s.entries[i]
		if e.Kind == EntryImage {
			s.OpenImagePreview(e.Image)
			return
		}
	}
	if len(s.pendingImages) > 0 {
		img := s.pendingImages[len(s.pendingImages)-1]
		s.OpenImagePreview(ImageRef{Path: img.sourcePath, Label: img.filename, Source: "pending", Data: img.img.Data, MIME: img.img.MIME})
		return
	}
	s.toast("No image to preview", s.theme.Warning)
	s.SetStatus("No image to preview")
}

func (s *Shell) imagePreviewRefs() []ImageRef {
	refs := make([]ImageRef, 0, len(s.entries)+len(s.pendingImages))
	seen := map[string]bool{}
	add := func(ref ImageRef) {
		key := ref.identity()
		if key != "" {
			if seen[key] {
				return
			}
			seen[key] = true
		}
		refs = append(refs, ref)
	}
	for _, e := range s.entries {
		if e.Kind == EntryImage {
			add(e.Image)
		}
	}
	for _, img := range s.pendingImages {
		add(ImageRef{Path: img.sourcePath, Label: img.filename, Source: "pending", Data: img.img.Data, MIME: img.img.MIME})
	}
	return refs
}

func (s *Shell) imagePreviewTitle(ref ImageRef, index, total int) string {
	title := s.trUI("Image")
	if strings.TrimSpace(ref.Label) != "" {
		title += " \u00b7 " + ref.Label
	}
	if w, h, ok := imageRefDimensions(ref); ok {
		title += fmt.Sprintf(" \u00b7 %d\u00d7%d", w, h)
	}
	if total > 1 {
		title += fmt.Sprintf(" \u00b7 %d/%d", index, total)
	}
	return title
}

func (s *Shell) imagePreviewHint(index, total int) string {
	if total > 1 {
		return fmt.Sprintf("\u2190/\u2192 %d/%d \u00b7 %s", index, total, s.trUI("esc close \u00b7 click outside to close"))
	}
	return s.trUI("esc close \u00b7 click outside to close")
}

// OpenImagePreview opens a fullscreen preview for ref. Esc or a click
// outside the card closes it.
func (s *Shell) OpenImagePreview(ref ImageRef) {
	if s.imagePreview != nil || s.approval != nil || s.liveTopLayer() != nil {
		return
	}
	th := s.theme
	refs := s.imagePreviewRefs()
	index := -1
	for i, candidate := range refs {
		if candidate.identity() == ref.identity() {
			index = i
			break
		}
	}
	if index < 0 {
		refs = append([]ImageRef{ref}, refs...)
		index = 0
	}
	state := &imagePreviewState{ref: refs[index], refs: refs, index: index, zoom: 1}
	s.imagePreview = state
	cleanup := func() { s.imagePreview = nil }
	dlg := widgets.NewDialog(widgets.DialogOptions{
		ID:          "image.preview",
		Title:       s.imagePreviewTitle(refs[index], index+1, len(refs)),
		Width:       80,
		Style:       core.Style{Bg: th.Surface, Fg: th.Text},
		BorderStyle: core.Style{Fg: th.Accent},
		OnClose:     cleanup,
	})
	dlg.Root.Style.Padding = core.Symmetric(0, 0)
	dlg.Card.Style.Width = core.Percent(100)
	dlg.Card.Style.Height = core.Percent(100)
	dlg.Card.Style.MaxWidth = core.Percent(100)
	dlg.Card.Style.MaxHeight = core.Percent(100)
	dlg.Body.Style.FlexGrow = 1
	dlg.Body.Style.FlexShrink = 1
	dlg.Body.Style.MinHeight = core.Px(1)
	canvas := s.previewCanvasNode(state)
	dlg.Body.AddChild(canvas)
	hint := widgets.NewText("image.preview.hint", widgets.TextOptions{
		Text:  s.previewHint(state),
		Style: core.Style{Fg: th.Muted},
		Wrap:  textutil.NoWrap,
	})
	hint.Node.Style.Height = core.Px(1)
	dlg.Footer.AddChild(hint.Node)
	state.dlg = dlg
	state.body = dlg.Body
	state.canvas = canvas
	state.hint = hint
	origKey := dlg.Root.KeyFunc
	dlg.Root.KeyFunc = func(n *core.Node, ev *core.KeyEvent) bool {
		if ev.Key == core.KeyLeft || ev.Key == core.KeyRight {
			if len(refs) > 1 {
				delta := 1
				if ev.Key == core.KeyLeft {
					delta = -1
				}
				s.stepImagePreview(delta)
				return true
			}
		}
		if ev.Key == core.KeyRune {
			switch ev.Rune {
			case '+', '=':
				s.zoomImagePreview(1)
				return true
			case '-', '_':
				s.zoomImagePreview(-1)
				return true
			case 'r', 'R':
				s.rotateImagePreview()
				return true
			case '0':
				s.resetImagePreviewTransform()
				return true
			}
		}
		if origKey != nil {
			return origKey(n, ev)
		}
		return false
	}
	r := route.Route{Kind: route.Dialog, ID: "image.preview"}
	s.nav.Bind(r, opentui.ViewBinding{
		Node: dlg.Root, Focus: dlg.Root, Modal: true,
		Close: dlg.Close, OnClose: cleanup,
	})
	if !s.nav.Push(r) {
		cleanup()
		dlg.Close()
	}
}

func (s *Shell) stepImagePreview(delta int) {
	state := s.imagePreview
	if state == nil || len(state.refs) < 2 {
		return
	}
	state.index = (state.index + delta + len(state.refs)) % len(state.refs)
	state.ref = state.refs[state.index]
	state.zoom = 1
	state.rotate = 0
	s.rebuildImagePreview()
}

func (s *Shell) rebuildImagePreview() {
	state := s.imagePreview
	if state == nil || state.dlg == nil || state.body == nil {
		return
	}
	if state.canvas != nil {
		state.body.RemoveChild(state.canvas)
	}
	state.canvas = s.previewCanvasNode(state)
	state.body.AddChild(state.canvas)
	state.dlg.SetTitle(s.previewTitle(state))
	if state.hint != nil {
		state.hint.SetText(s.previewHint(state))
	}
	state.dlg.Root.MarkDirty()
}

func (s *Shell) zoomImagePreview(delta int) {
	state := s.imagePreview
	if state == nil {
		return
	}
	if state.zoom < 1 {
		state.zoom = 1
	}
	state.zoom += delta
	if state.zoom < 1 {
		state.zoom = 1
	}
	if state.zoom > 4 {
		state.zoom = 4
	}
	s.rebuildImagePreview()
}

func (s *Shell) rotateImagePreview() {
	state := s.imagePreview
	if state == nil {
		return
	}
	state.rotate = (state.rotate + 90) % 360
	s.rebuildImagePreview()
}

func (s *Shell) resetImagePreviewTransform() {
	state := s.imagePreview
	if state == nil {
		return
	}
	state.zoom = 1
	state.rotate = 0
	s.rebuildImagePreview()
}

func previewZoom(state *imagePreviewState) int {
	if state == nil || state.zoom < 1 {
		return 1
	}
	return state.zoom
}

func (s *Shell) previewTitle(state *imagePreviewState) string {
	title := s.imagePreviewTitle(state.ref, state.index+1, len(state.refs))
	if z := previewZoom(state); z > 1 {
		title += " · " + s.trUI("zoom") + fmt.Sprintf(" %dx", z)
	}
	if r := state.rotate % 360; r != 0 {
		title += fmt.Sprintf(" · %d\u00b0", r)
	}
	return title
}

func (s *Shell) previewHint(state *imagePreviewState) string {
	base := s.imagePreviewHint(state.index+1, len(state.refs))
	controls := s.trUI("+/- zoom · r rotate · 0 reset")
	if base == "" {
		return controls
	}
	return base + " · " + controls
}

func (s *Shell) previewCanvasNode(state *imagePreviewState) *core.Node {
	ref := state.ref
	if previewZoom(state) > 1 || state.rotate%360 != 0 {
		if transformed, ok := transformPreviewRef(ref, previewZoom(state), state.rotate); ok {
			ref = transformed
		}
	}
	return s.imageEntryNode("image.preview.canvas", ref, 0)
}

// transformPreviewRef returns a rotated and center-cropped (zoomed) copy of
// ref encoded as PNG. The original ref is kept for navigation and titles.
func transformPreviewRef(ref ImageRef, zoom, rotate int) (ImageRef, bool) {
	if zoom < 1 {
		zoom = 1
	}
	rotate = ((rotate % 360) + 360) % 360
	if zoom == 1 && rotate == 0 {
		return ref, true
	}
	var data []byte
	if len(ref.Data) > 0 {
		data = ref.Data
	} else if ref.Path != "" {
		f, err := os.Open(ref.Path)
		if err != nil {
			return ref, false
		}
		data, err = io.ReadAll(io.LimitReader(f, ggimage.MaxSize+1))
		f.Close()
		if err != nil || len(data) == 0 {
			return ref, false
		}
	} else {
		return ref, false
	}
	src, err := ggimage.DecodeVerified(data)
	if err != nil {
		return ref, false
	}
	out := rotateImageDeg(src, rotate)
	if zoom > 1 {
		b := out.Bounds()
		cw, ch := b.Dx()/zoom, b.Dy()/zoom
		if cw < 1 {
			cw = 1
		}
		if ch < 1 {
			ch = 1
		}
		crop := image.NewRGBA(image.Rect(0, 0, cw, ch))
		stddraw.Draw(crop, crop.Bounds(), out, image.Pt(b.Min.X+(b.Dx()-cw)/2, b.Min.Y+(b.Dy()-ch)/2), stddraw.Src)
		out = crop
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, out); err != nil {
		return ref, false
	}
	transformed := ref
	transformed.Path = ""
	transformed.Data = buf.Bytes()
	transformed.MIME = "image/png"
	return transformed, true
}

func rotateImageDeg(src image.Image, deg int) image.Image {
	deg = ((deg % 360) + 360) % 360
	if deg == 0 {
		return src
	}
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	var dst *image.RGBA
	switch deg {
	case 90:
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < w; y++ {
			for x := 0; x < h; x++ {
				dst.Set(x, y, src.At(b.Min.X+y, b.Min.Y+h-1-x))
			}
		}
	case 180:
		dst = image.NewRGBA(image.Rect(0, 0, w, h))
		for y := 0; y < h; y++ {
			for x := 0; x < w; x++ {
				dst.Set(x, y, src.At(b.Min.X+w-1-x, b.Min.Y+h-1-y))
			}
		}
	default: // 270
		dst = image.NewRGBA(image.Rect(0, 0, h, w))
		for y := 0; y < w; y++ {
			for x := 0; x < h; x++ {
				dst.Set(x, y, src.At(b.Min.X+w-1-y, b.Min.Y+x))
			}
		}
	}
	return dst
}
