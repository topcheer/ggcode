package tool

import (
	"archive/tar"
	"compress/gzip"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/topcheer/ggcode/internal/commands"
	"github.com/topcheer/ggcode/internal/util"
)

type SkillManifest struct {
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Version     string    `json:"version"`
	ExportedAt  time.Time `json:"exported_at"`
	ExportedBy  string    `json:"exported_by,omitempty"`
	Files       []string  `json:"files"`
	// Skipped lists entries left out of the bundle (symlinks whose target
	// lives outside the skill directory, broken links, non-regular files).
	Skipped []string `json:"skipped,omitempty"`
}

const MaxSkillBundleSize = 16 << 20

const skillHTTPTimeout = 30 * time.Second

func exportSkill(cmd *commands.Command, outputPath string) (*SkillManifest, string, error) {
	if cmd == nil {
		return nil, "", fmt.Errorf("skill is nil")
	}
	skillDir := skillDirFromPath(cmd.Path)
	if skillDir == "" {

		return exportSingleFileSkill(cmd, outputPath)
	}

	var files []string
	var skipped []string
	var total int64
	// Symlink targets are compared against the fully resolved skill root so
	// that an in-tree link still counts as inside when the skill directory
	// itself is reached through a symlinked path.
	realRoot, err := filepath.EvalSymlinks(skillDir)
	if err != nil {
		realRoot = skillDir
	}
	walkErr := filepath.WalkDir(skillDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		rel, err := filepath.Rel(skillDir, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		if rel == ".." || strings.HasPrefix(rel, "../") || filepath.IsAbs(rel) {
			return fmt.Errorf("file %q escapes the skill directory", rel)
		}

		base := filepath.Base(rel)
		if strings.HasPrefix(base, ".") || base == "go.sum" {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return nil
		}
		size := info.Size()
		if info.Mode()&os.ModeSymlink != 0 {
			// Never follow a link out of the skill directory: only an in-tree
			// target is packed (as the file the link points to); anything else
			// is left out and reported.
			target, terr := filepath.EvalSymlinks(p)
			if terr != nil {
				skipped = append(skipped, rel+" (broken symlink)")
				return nil
			}
			if !pathWithinDir(realRoot, target) {
				skipped = append(skipped, rel+" -> "+target+" (outside the skill directory)")
				return nil
			}
			tinfo, terr := os.Stat(target)
			if terr != nil || !tinfo.Mode().IsRegular() {
				skipped = append(skipped, rel+" (not a regular file)")
				return nil
			}
			size = tinfo.Size()
		}
		if size > MaxSkillBundleSize {
			return fmt.Errorf("file %s is too large (%d bytes, max %d)", rel, size, MaxSkillBundleSize)
		}

		total += size
		if total > MaxSkillBundleSize {
			return fmt.Errorf("skill directory total size %d exceeds max %d", total, MaxSkillBundleSize)
		}
		files = append(files, rel)
		return nil
	})
	if walkErr != nil {
		return nil, "", walkErr
	}

	if len(files) == 0 {
		return nil, "", fmt.Errorf("skill directory %s has no files to export", skillDir)
	}

	manifest := &SkillManifest{
		Name:        cmd.Name,
		Description: cmd.Description,
		Version:     cmd.Version,
		ExportedAt:  time.Now().UTC(),
		ExportedBy:  "ggcode",
		Files:       files,
		Skipped:     skipped,
	}

	if err := writeBundle(outputPath, manifest, skillDir, files); err != nil {
		return nil, "", err
	}
	return manifest, outputPath, nil
}

// pathWithinDir reports whether target lies inside root. Both paths are made
// absolute first; root should already be symlink-resolved by the caller.
func pathWithinDir(root, target string) bool {
	absRoot, err := filepath.Abs(root)
	if err != nil {
		return false
	}
	absTarget, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(absRoot, absTarget)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, "../") && !filepath.IsAbs(rel)
}

func exportSingleFileSkill(cmd *commands.Command, outputPath string) (*SkillManifest, string, error) {
	manifest := &SkillManifest{
		Name:        cmd.Name,
		Description: cmd.Description,
		Version:     cmd.Version,
		ExportedAt:  time.Now().UTC(),
		ExportedBy:  "ggcode",
		Files:       []string{filepath.Base(cmd.Path)},
	}

	tmpDir, err := os.MkdirTemp("", "ggcode-skill-export-")
	if err != nil {
		return nil, "", err
	}
	defer os.RemoveAll(tmpDir)

	dst := filepath.Join(tmpDir, filepath.Base(cmd.Path))
	if err := copyFile(cmd.Path, dst); err != nil {
		return nil, "", err
	}

	if err := writeBundle(outputPath, manifest, tmpDir, manifest.Files); err != nil {
		return nil, "", err
	}
	return manifest, outputPath, nil
}

func writeBundle(outputPath string, manifest *SkillManifest, baseDir string, files []string) (err error) {
	f, err := os.Create(outputPath)
	if err != nil {
		return fmt.Errorf("cannot create output file: %w", err)
	}
	defer func() {
		if cerr := f.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	gw := gzip.NewWriter(f)
	tw := tar.NewWriter(gw)

	defer func() {
		if cerr := tw.Close(); cerr != nil && err == nil {
			err = cerr
		}
		if cerr := gw.Close(); cerr != nil && err == nil {
			err = cerr
		}
	}()

	manifestData, _ := json.MarshalIndent(manifest, "", "  ")
	if err := writeTarEntry(tw, manifestFileName, manifestData); err != nil {
		return err
	}

	for _, name := range files {
		data, err := os.ReadFile(filepath.Join(baseDir, name))
		if err != nil {
			return fmt.Errorf("cannot read %s: %w", name, err)
		}
		if err := writeTarEntry(tw, name, data); err != nil {
			return err
		}
	}
	return nil
}

func importSkill(sourcePath, destDir string) (*SkillManifest, string, error) {
	reader, cleanup, err := openSkillSource(sourcePath)
	if err != nil {
		return nil, "", err
	}
	defer cleanup()

	manifest, files, err := readBundle(reader)
	if err != nil {
		return nil, "", err
	}
	if len(files) == 0 {
		return nil, "", fmt.Errorf("skill bundle contains no files")
	}

	skillName := sanitizeSkillName(manifest.Name)
	if skillName == "" {
		return nil, "", fmt.Errorf("skill bundle has invalid name in manifest")
	}

	skillDir := filepath.Join(destDir, skillName)
	// Never merge into an installed skill: a re-import used to drop the new
	// files over the old directory, leaving stale scripts of the previous
	// version beside the new SKILL.md. Refuse and let the caller remove the
	// old copy first.
	if _, err := os.Stat(skillDir); err == nil {
		return nil, "", fmt.Errorf("skill %q is already installed at %s; remove it before importing again", skillName, skillDir)
	} else if !os.IsNotExist(err) {
		return nil, "", fmt.Errorf("cannot check %s: %w", skillDir, err)
	}

	// Validate every entry before anything is written, then extract into a
	// private staging directory beside the target and rename it into place,
	// so an unsafe entry or a failed write leaves no half-installed skill.
	for name := range files {
		if err := checkSkillBundlePath(name); err != nil {
			return nil, "", err
		}
	}
	if err := os.MkdirAll(destDir, 0755); err != nil {
		return nil, "", fmt.Errorf("cannot create skills directory: %w", err)
	}
	staging, err := os.MkdirTemp(destDir, ".ggskill-import-")
	if err != nil {
		return nil, "", fmt.Errorf("cannot create staging directory in %s: %w", destDir, err)
	}
	defer os.RemoveAll(staging)
	stagedDir := filepath.Join(staging, skillName)

	for name, data := range files {
		clean := filepath.ToSlash(filepath.Clean(name))
		if filepath.Base(clean) == manifestFileName {
			continue
		}
		outPath := filepath.Join(stagedDir, filepath.FromSlash(clean))
		if err := os.MkdirAll(filepath.Dir(outPath), 0755); err != nil {
			return nil, "", fmt.Errorf("cannot create directory for %s: %w", clean, err)
		}
		if err := os.WriteFile(outPath, data, 0644); err != nil {
			return nil, "", fmt.Errorf("cannot write %s: %w", clean, err)
		}
	}
	if err := os.Rename(stagedDir, skillDir); err != nil {
		return nil, "", fmt.Errorf("cannot install skill at %s: %w", skillDir, err)
	}

	return manifest, skillDir, nil
}

// checkSkillBundlePath rejects a bundle entry that would escape the skill
// directory when extracted.
func checkSkillBundlePath(name string) error {
	clean := filepath.ToSlash(filepath.Clean(name))
	if clean != name || strings.HasPrefix(clean, "/") || strings.HasPrefix(clean, "../") || clean == ".." || strings.Contains(clean, "/../") {
		return fmt.Errorf("refusing to extract file with unsafe path: %s", name)
	}
	return nil
}

func openSkillSource(source string) (io.Reader, func(), error) {
	source = strings.TrimSpace(source)
	if source == "" {
		return nil, nil, fmt.Errorf("source path is empty")
	}

	if strings.HasPrefix(source, "http://") || strings.HasPrefix(source, "https://") {

		u, err := url.Parse(source)
		if err != nil {
			return nil, nil, fmt.Errorf("invalid import URL: %w", err)
		}
		if isPrivateHost(u.Hostname()) {
			return nil, nil, fmt.Errorf("refusing to import skill from private/loopback host %q", u.Hostname())
		}
		ctx, cancel := context.WithTimeout(context.Background(), skillHTTPTimeout)
		defer cancel()

		addrs, lerr := net.DefaultResolver.LookupIPAddr(ctx, u.Hostname())
		if lerr != nil {
			return nil, nil, fmt.Errorf("cannot resolve skill import host %q: %w", u.Hostname(), lerr)
		}
		for _, a := range addrs {
			if ip := a.IP; ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified() {
				return nil, nil, fmt.Errorf("refusing to import skill from %q: resolves to private address %s", u.Hostname(), ip)
			}
		}
		var base *http.Transport
		if dt, ok := http.DefaultTransport.(*http.Transport); ok {
			base = dt.Clone()
		} else {
			base = &http.Transport{}
		}
		proxyInUse := isProxyConfigured(base, u)
		if !proxyInUse {
			origDial := base.DialContext
			if origDial == nil {
				d := &net.Dialer{}
				origDial = d.DialContext
			}
			base.DialContext = func(dialCtx context.Context, network, addr string) (net.Conn, error) {
				host, port, err := net.SplitHostPort(addr)
				if err != nil {
					return nil, fmt.Errorf("invalid address: %w", err)
				}
				dialAddr, err := resolvePublicDialAddress(dialCtx, host, port, net.DefaultResolver.LookupIPAddr)
				if err != nil {
					return nil, err
				}
				return origDial(dialCtx, network, dialAddr)
			}
		}
		client := &http.Client{
			Transport: base,
			Timeout:   skillHTTPTimeout,
			CheckRedirect: func(req *http.Request, via []*http.Request) error {
				if len(via) >= 5 {
					return fmt.Errorf("too many redirects")
				}
				if isPrivateHost(req.URL.Hostname()) {
					return fmt.Errorf("redirect to private host %q refused", req.URL.Hostname())
				}

				if rerr := rejectIfHostResolvesPrivate(req.Context(), req.URL.Hostname(), net.DefaultResolver.LookupIPAddr); rerr != nil {
					return fmt.Errorf("redirect to %q refused: %w", req.URL.Hostname(), rerr)
				}
				return nil
			},
		}
		resp, err := client.Get(source)
		if err != nil {
			return nil, nil, fmt.Errorf("cannot download skill from %s: %w", source, err)
		}
		if resp.StatusCode != http.StatusOK {
			resp.Body.Close()
			return nil, nil, fmt.Errorf("download failed: HTTP %d", resp.StatusCode)
		}
		return resp.Body, func() { resp.Body.Close() }, nil
	}

	if strings.HasPrefix(source, "~/") {
		if home := util.HomeDir(); home != "" {
			source = filepath.Join(home, source[2:])
		}
	}

	f, err := os.Open(source)
	if err != nil {
		return nil, nil, fmt.Errorf("cannot open %s: %w", source, err)
	}
	return f, func() { f.Close() }, nil
}

func readBundle(reader io.Reader) (*SkillManifest, map[string][]byte, error) {

	lr := &io.LimitedReader{R: reader, N: MaxSkillBundleSize + 1}

	gw, err := gzip.NewReader(lr)
	if err != nil {
		return nil, nil, fmt.Errorf("invalid gzip format: %w", err)
	}
	defer gw.Close()

	tw := tar.NewReader(gw)
	files := make(map[string][]byte)
	var manifest *SkillManifest
	var total int64

	for {
		header, err := tw.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("error reading bundle: %w", err)
		}

		if header.Typeflag != tar.TypeReg {
			continue
		}

		name := header.Name
		if name == "." || name == "" {
			continue
		}

		data, err := io.ReadAll(io.LimitReader(tw, MaxSkillBundleSize+1))
		if err != nil {
			return nil, nil, fmt.Errorf("error reading %s from bundle: %w", name, err)
		}
		if int64(len(data)) > MaxSkillBundleSize {
			return nil, nil, fmt.Errorf("bundle exceeds max size of %d bytes", MaxSkillBundleSize)
		}

		total += int64(len(data))
		if total > MaxSkillBundleSize {
			return nil, nil, fmt.Errorf("bundle total decompressed size exceeds %d bytes", MaxSkillBundleSize)
		}

		if name == manifestFileName {
			var m SkillManifest
			if err := json.Unmarshal(data, &m); err != nil {
				return nil, nil, fmt.Errorf("invalid manifest.json: %w", err)
			}
			manifest = &m
		} else {
			files[name] = data
		}
	}

	if manifest == nil {
		return nil, nil, fmt.Errorf("bundle is missing manifest.json -- not a valid .ggskill file")
	}
	return manifest, files, nil
}

const manifestFileName = "manifest.json"

func skillDirFromPath(skillPath string) string {
	if skillPath == "" {
		return ""
	}
	if filepath.Base(skillPath) == "SKILL.md" {
		return filepath.Dir(skillPath)
	}
	return ""
}

func writeTarEntry(tw *tar.Writer, name string, data []byte) error {
	header := &tar.Header{
		Name:     name,
		Size:     int64(len(data)),
		Mode:     0644,
		ModTime:  time.Now(),
		Typeflag: tar.TypeReg,
	}
	if err := tw.WriteHeader(header); err != nil {
		return fmt.Errorf("cannot write tar header for %s: %w", name, err)
	}
	if _, err := tw.Write(data); err != nil {
		return fmt.Errorf("cannot write tar content for %s: %w", name, err)
	}
	return nil
}

func copyFile(src, dst string) error {
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	return os.WriteFile(dst, data, 0644)
}

func sanitizeSkillName(name string) string {
	name = strings.TrimSpace(name)
	name = strings.ToLower(name)
	var sb strings.Builder
	for _, r := range name {
		if (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '-' || r == '_' {
			sb.WriteRune(r)
		} else if r == ' ' {
			sb.WriteRune('-')
		}
	}
	return sb.String()
}
