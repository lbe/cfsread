package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

const sfpgCommit = "c3daf41026756c68ef47f77f71a20d56e4c48264"

// corpus describes a pinned upstream archive and the files selected from it.
type corpus struct {
	name  string
	url   string
	files int
	bytes int64
	// archiveSHA, when set, is the SHA-256 of the whole archive.
	archiveSHA string
	// manifestSHA, when set, is the SHA-256 of the sorted
	// "<sha256>  <path>\n" lines of the selected files.
	manifestSHA string
	// selected reports whether a path below the archive's top directory
	// belongs to the corpus.
	selected func(parts []string) bool
}

var corpora = []corpus{
	{
		name:        "sfpg-go",
		url:         "https://codeload.github.com/lbe/sfpg-go/tar.gz/" + sfpgCommit,
		files:       68,
		bytes:       517368,
		manifestSHA: "155472d7990c4a95ae1caa6dfff7310251d97845b2e614ab8bfee696551e234a",
		selected:    sfpgSelected,
	},
	{
		name:       "perl-5.16.3",
		url:        "https://www.cpan.org/src/5.0/perl-5.16.3.tar.gz",
		files:      569,
		bytes:      10426257,
		archiveSHA: "69cf08dca0565cec2c5c6c2f24b87f986220462556376275e5431cc2204dedb6",
		selected:   perlSelected,
	},
}

// sfpgSelected matches the files that sfpg-go embeds from web/static and
// web/templates. Like go:embed, it excludes names that begin with . or _.
func sfpgSelected(parts []string) bool {
	if len(parts) < 2 || parts[0] != "web" || (parts[1] != "static" && parts[1] != "templates") {
		return false
	}
	for _, part := range parts {
		if strings.HasPrefix(part, ".") || strings.HasPrefix(part, "_") {
			return false
		}
	}
	return true
}

// perlSelected matches .pm files under lib and under cpan/*/lib, dist/*/lib,
// and ext/*/lib.
func perlSelected(parts []string) bool {
	if !strings.HasSuffix(parts[len(parts)-1], ".pm") {
		return false
	}
	return parts[0] == "lib" ||
		(slices.Contains([]string{"cpan", "dist", "ext"}, parts[0]) && len(parts) > 2 && parts[2] == "lib")
}

// pathParts splits a tar member name into its components. A leading slash
// becomes a "/" component, and empty and "." components are dropped.
func pathParts(name string) []string {
	var parts []string
	if strings.HasPrefix(name, "/") {
		parts = append(parts, "/")
	}
	for part := range strings.SplitSeq(name, "/") {
		if part != "" && part != "." {
			parts = append(parts, part)
		}
	}
	return parts
}

func download(url, path string) error {
	resp, err := http.Get(url) //nolint:gosec // URLs come from the pinned corpus list
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("download %s: %s", url, resp.Status)
	}
	file, err := os.Create(path) //nolint:gosec // path is inside the scratch directory
	if err != nil {
		return err
	}
	if _, err := io.Copy(file, resp.Body); err != nil {
		_ = file.Close()
		return fmt.Errorf("download %s: %w", url, err)
	}
	return file.Close()
}

// unpack writes the corpus files selected from archive below destination
// and checks them against the corpus pins.
func unpack(c corpus, archive, destination string) error {
	data, err := os.ReadFile(archive) //nolint:gosec // archive path is chosen by the operator
	if err != nil {
		return err
	}
	if c.archiveSHA != "" && sha256Hex(data) != c.archiveSHA {
		return fmt.Errorf("%s archive checksum mismatch", c.name)
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return err
	}
	manifest := map[string]string{}
	var total int64
	tr := tar.NewReader(gz)
	for {
		header, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		parts := pathParts(header.Name)
		if header.Typeflag != tar.TypeReg || len(parts) < 2 || !c.selected(parts[1:]) {
			continue
		}
		for _, part := range parts {
			if part == ".." || part == "/" || strings.ContainsAny(part, `\:`) {
				return fmt.Errorf("unexpected archive path: %s", header.Name)
			}
		}
		name := strings.Join(parts[1:], "/")
		if _, ok := manifest[name]; ok {
			return fmt.Errorf("duplicate file in archive: %s", name)
		}
		payload, err := io.ReadAll(tr)
		if err != nil {
			return err
		}
		item := filepath.Join(destination, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(item), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(item, payload, 0o600); err != nil { //nolint:gosec // components were checked above
			return err
		}
		manifest[name] = sha256Hex(payload)
		total += int64(len(payload))
	}
	if len(manifest) != c.files || total != c.bytes {
		return fmt.Errorf("%s corpus file count or byte total differs from the pin", c.name)
	}
	if c.manifestSHA != "" && manifestDigest(manifest) != c.manifestSHA {
		return fmt.Errorf("%s file manifest checksum mismatch", c.name)
	}
	return nil
}

func manifestDigest(manifest map[string]string) string {
	names := make([]string, 0, len(manifest))
	for name := range manifest {
		names = append(names, name)
	}
	slices.Sort(names)
	var lines strings.Builder
	for _, name := range names {
		fmt.Fprintf(&lines, "%s  %s\n", manifest[name], name)
	}
	return sha256Hex([]byte(lines.String()))
}

func sha256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}
