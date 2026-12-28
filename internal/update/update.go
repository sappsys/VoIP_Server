// Package update finds out whether a newer release of the PBX is published, and
// installs it: the program file for this system is downloaded, checked against the
// release's SHA256SUMS and tried out before it replaces the running one.
package update

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

// LatestURL is where GitHub names the latest published release. A build for testing
// can set another with -ldflags "-X ...update.LatestURL=...".
var LatestURL = "https://api.github.com/repos/sappsys/VoIP_Server/releases/latest"

const (
	maxAPIBytes    = 1 << 20   // the release description
	maxSumsBytes   = 64 << 10  // SHA256SUMS
	maxBinaryBytes = 256 << 20 // one program file
	versionTimeout = 10 * time.Second
)

// Release is a published release.
type Release struct {
	Tag    string
	URL    string            // its page
	Assets map[string]string // file name -> download address
}

// Result is what the last check found.
type Result struct {
	Checked time.Time
	Latest  *Release // nil if the check failed
	Newer   bool     // Latest is newer than the running version
	Err     string
}

// Checker checks for and installs releases.
type Checker struct {
	Current string       // the running version
	API     string       // LatestURL; tests use their own
	Client  *http.Client // nil: a client with a timeout
	GOOS    string       // empty: this system
	GOARCH  string

	mu         sync.Mutex
	last       Result
	installing bool
}

func (c *Checker) client() *http.Client {
	if c.Client != nil {
		return c.Client
	}
	return &http.Client{Timeout: 5 * time.Minute}
}

// Last is the result of the latest check; its Checked is zero if none was made.
func (c *Checker) Last() Result {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.last
}

// Check asks for the latest release and remembers the answer.
func (c *Checker) Check(ctx context.Context) Result {
	r := Result{Checked: time.Now()}
	rel, err := c.latest(ctx)
	if err != nil {
		r.Err = err.Error()
	} else {
		r.Latest, r.Newer = rel, Newer(rel.Tag, c.Current)
	}
	c.mu.Lock()
	c.last = r
	c.mu.Unlock()
	return r
}

// Run checks after first and then every interval, until ctx ends.
func (c *Checker) Run(ctx context.Context, first, interval time.Duration, done func(Result)) {
	wait := first
	for {
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		r := c.Check(ctx)
		if done != nil && ctx.Err() == nil {
			done(r)
		}
		wait = interval
	}
}

func (c *Checker) get(ctx context.Context, url string, limit int64) ([]byte, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Voip-Server/"+c.Current)
	res, err := c.client().Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("%s answered %s", req.URL.Host, res.Status)
	}
	body, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(body)) > limit {
		return nil, fmt.Errorf("%s sent more than %d bytes", req.URL.Host, limit)
	}
	return body, nil
}

func (c *Checker) latest(ctx context.Context) (*Release, error) {
	api := c.API
	if api == "" {
		api = LatestURL
	}
	body, err := c.get(ctx, api, maxAPIBytes)
	if err != nil {
		return nil, fmt.Errorf("the latest release cannot be read: %w", err)
	}
	var v struct {
		Tag    string `json:"tag_name"`
		URL    string `json:"html_url"`
		Assets []struct {
			Name string `json:"name"`
			URL  string `json:"browser_download_url"`
		} `json:"assets"`
	}
	if err := json.Unmarshal(body, &v); err != nil {
		return nil, fmt.Errorf("the latest release cannot be read: %w", err)
	}
	if _, ok := parse(v.Tag); !ok {
		return nil, fmt.Errorf("the latest release has no version number: %q", v.Tag)
	}
	rel := &Release{Tag: v.Tag, URL: v.URL, Assets: map[string]string{}}
	for _, a := range v.Assets {
		rel.Assets[a.Name] = a.URL
	}
	return rel, nil
}

// AssetName is the name of the program file of a release for a system.
func AssetName(goos, goarch string) string {
	name := "voip-server-" + goos + "-" + goarch
	if goos == "windows" {
		name += ".exe"
	}
	return name
}

func (c *Checker) asset() string {
	goos, goarch := c.GOOS, c.GOARCH
	if goos == "" {
		goos, goarch = runtime.GOOS, runtime.GOARCH
	}
	return AssetName(goos, goarch)
}

// ErrBusy is returned while another install runs.
var ErrBusy = errors.New("an update is being installed already")

// Install puts a release in place of the program at exe. The old program is kept
// as exe+".previous". Nothing is replaced unless the new file matches the release's
// SHA256SUMS and reports the release's version when run.
func (c *Checker) Install(ctx context.Context, rel *Release, exe string) error {
	c.mu.Lock()
	if c.installing {
		c.mu.Unlock()
		return ErrBusy
	}
	c.installing = true
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.installing = false
		c.mu.Unlock()
	}()

	name := c.asset()
	binURL, sumsURL := rel.Assets[name], rel.Assets["SHA256SUMS"]
	if binURL == "" {
		return fmt.Errorf("release %s has no %s", rel.Tag, name)
	}
	if sumsURL == "" {
		return fmt.Errorf("release %s has no SHA256SUMS to check the download with", rel.Tag)
	}
	sums, err := c.get(ctx, sumsURL, maxSumsBytes)
	if err != nil {
		return fmt.Errorf("SHA256SUMS: %w", err)
	}
	want, err := sumFor(sums, name)
	if err != nil {
		return err
	}
	data, err := c.get(ctx, binURL, maxBinaryBytes)
	if err != nil {
		return fmt.Errorf("download of %s: %w", name, err)
	}
	if got := sha256.Sum256(data); hex.EncodeToString(got[:]) != want {
		return fmt.Errorf("the download of %s does not match SHA256SUMS", name)
	}

	next := exe + ".new"
	if err := os.WriteFile(next, data, 0o755); err != nil {
		return fmt.Errorf("the new program cannot be saved: %w", err)
	}
	if err := checkVersion(ctx, next, rel.Tag); err != nil {
		_ = os.Remove(next)
		return err
	}
	previous := exe + ".previous"
	_ = os.Remove(previous)
	if err := os.Rename(exe, previous); err != nil {
		_ = os.Remove(next)
		return fmt.Errorf("the running program cannot be set aside: %w", err)
	}
	if err := os.Rename(next, exe); err != nil {
		_ = os.Rename(previous, exe)
		_ = os.Remove(next)
		return fmt.Errorf("the new program cannot be put in place: %w", err)
	}
	return nil
}

// sumFor finds a file's checksum in a SHA256SUMS file.
func sumFor(sums []byte, name string) (string, error) {
	sc := bufio.NewScanner(bytes.NewReader(sums))
	for sc.Scan() {
		f := strings.Fields(sc.Text())
		if len(f) == 2 && strings.TrimPrefix(f[1], "*") == name && len(f[0]) == 64 {
			return strings.ToLower(f[0]), nil
		}
	}
	return "", fmt.Errorf("SHA256SUMS has no line for %s", name)
}

// checkVersion runs a program file with -version and expects tag.
func checkVersion(ctx context.Context, path, tag string) error {
	abs, err := filepath.Abs(path)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	out, err := exec.CommandContext(ctx, abs, "-version").Output()
	if err != nil {
		return fmt.Errorf("the new program does not start here: %w", err)
	}
	if got := strings.TrimSpace(string(out)); got != tag {
		return fmt.Errorf("the new program says it is %q, not %s", got, tag)
	}
	return nil
}

var versionRE = regexp.MustCompile(`^v?(\d+)\.(\d+)(?:\.(\d+))?(alpha|beta|rc)?(\d*)$`)

type version struct{ nums [5]int }

// parse reads v1.2.3, v0.2.5beta, v0.1.4alpha and the like. Within one number an
// alpha comes before a beta, a beta before an rc, and an rc before the release.
func parse(s string) (version, bool) {
	m := versionRE.FindStringSubmatch(strings.TrimSpace(s))
	if m == nil {
		return version{}, false
	}
	var v version
	for i, p := range []string{m[1], m[2], m[3]} {
		v.nums[i], _ = strconv.Atoi(p)
	}
	v.nums[3] = map[string]int{"alpha": 0, "beta": 1, "rc": 2, "": 3}[m[4]]
	v.nums[4], _ = strconv.Atoi(m[5])
	return v, true
}

// Newer reports whether version a comes after version b. A version that cannot be
// read is never newer, and every version is newer than one that cannot be read.
func Newer(a, b string) bool {
	va, ok := parse(a)
	if !ok {
		return false
	}
	vb, ok := parse(b)
	if !ok {
		return true
	}
	for i := range va.nums {
		if va.nums[i] != vb.nums[i] {
			return va.nums[i] > vb.nums[i]
		}
	}
	return false
}
