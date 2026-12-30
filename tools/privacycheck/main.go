// Command privacycheck fails if git content holds details of a real network:
// MAC addresses, IP addresses, e-mail addresses or personal NAS hostnames.
// Secret scanners look for credentials and usually miss these.
//
// Findings show the place and kind but never the value, as CI logs may be public.
package main

import (
	"bufio"
	"bytes"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"os"
	"os/exec"
	"path"
	"regexp"
	"strconv"
	"strings"
)

var (
	macRE  = regexp.MustCompile(`(?i)\b[0-9a-f]{2}(?:[:-][0-9a-f]{2}){5}\b`)
	ipv4RE = regexp.MustCompile(`\b\d{1,3}(?:\.\d{1,3}){3}\b`)
	// Matches whole words, so that code such as Type::Add is not cut down to an address.
	ipv6RE  = regexp.MustCompile(`(?i)[0-9a-z]*:[0-9a-z]*:[0-9a-z:]*`)
	emailRE = regexp.MustCompile(`(?i)[a-z0-9._%+-]+@[a-z0-9.-]+\.[a-z]{2,}`)
	hostRE  = regexp.MustCompile(`(?i)\b[a-z0-9-]+\.(?:synology\.me|myds\.me|diskstation\.me|quickconnect\.to|ui\.direct)\b|\bquickconnect\.to/[a-z0-9-]+`)

	// Ranges reserved for documentation, plus local-only and placeholder ones.
	allowedNets = []netip.Prefix{
		netip.MustParsePrefix("192.0.2.0/24"),
		netip.MustParsePrefix("198.51.100.0/24"),
		netip.MustParsePrefix("203.0.113.0/24"),
		netip.MustParsePrefix("127.0.0.0/8"),
		netip.MustParsePrefix("0.0.0.0/32"),
		netip.MustParsePrefix("2001:db8::/32"),
		netip.MustParsePrefix("::/127"),
	}
	allowedMACPrefixes  = []string{"00:00:5e:00:53:", "00:00:00:00:00:00", "ff:ff:ff:ff:ff:ff"}
	allowedEmailDomains = []string{"users.noreply.github.com", "example.com", "example.org", "example.net"}
	allowedEmails       = []string{"noreply@github.com", "noreply@anthropic.com", "git@github.com", "support@github.com"}
)

// check returns the kinds of private detail found in a line.
func check(line string) []string {
	var kinds []string
	for _, m := range macRE.FindAllString(line, -1) {
		if !allowedMAC(m) {
			kinds = append(kinds, "MAC address")
		}
	}
	for _, re := range []*regexp.Regexp{ipv4RE, ipv6RE} {
		for _, m := range re.FindAllString(line, -1) {
			if addr, err := netip.ParseAddr(m); err == nil && !allowedIP(addr) {
				kinds = append(kinds, "IP address")
			}
		}
	}
	for _, m := range emailRE.FindAllString(line, -1) {
		if !allowedEmail(m) {
			kinds = append(kinds, "e-mail address")
		}
	}
	if hostRE.MatchString(line) {
		kinds = append(kinds, "personal hostname")
	}
	return kinds
}

func allowedMAC(mac string) bool {
	mac = strings.ToLower(strings.ReplaceAll(mac, "-", ":"))
	for _, p := range allowedMACPrefixes {
		if strings.HasPrefix(mac, p) {
			return true
		}
	}
	return false
}

func allowedIP(addr netip.Addr) bool {
	for _, p := range allowedNets {
		if p.Contains(addr) {
			return true
		}
	}
	return false
}

func allowedEmail(email string) bool {
	email = strings.ToLower(email)
	for _, e := range allowedEmails {
		if email == e {
			return true
		}
	}
	_, domain, _ := strings.Cut(email, "@")
	for _, d := range allowedEmailDomains {
		if domain == d {
			return true
		}
	}
	return false
}

func gitOut(cmd *exec.Cmd) ([]byte, error) {
	cmd.Stderr = os.Stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git: %w", err)
	}
	return out, nil
}

// readIndexBlobs reads indexed file contents in one batch without passing paths as CLI args.
func readIndexBlobs(paths []string) (map[string][]byte, error) {
	if len(paths) == 0 {
		return nil, nil
	}
	var stdin bytes.Buffer
	for _, p := range paths {
		stdin.WriteByte(':')
		stdin.WriteString(p)
		stdin.WriteByte('\n')
	}
	cmd := exec.Command("git", "cat-file", "--batch")
	cmd.Stdin = &stdin
	out, err := gitOut(cmd)
	if err != nil {
		return nil, err
	}

	r := bufio.NewReader(bytes.NewReader(out))
	blobs := make(map[string][]byte, len(paths))
	for _, p := range paths {
		header, err := r.ReadString('\n')
		if err != nil {
			return nil, fmt.Errorf("reading cat-file header for %s: %w", p, err)
		}
		fields := strings.Fields(strings.TrimSpace(header))
		if len(fields) < 3 || fields[1] == "missing" {
			return nil, fmt.Errorf("missing git index object for %s", p)
		}
		size, err := strconv.Atoi(fields[len(fields)-1])
		if err != nil || size < 0 {
			return nil, fmt.Errorf("invalid git object size for %s", p)
		}
		buf := make([]byte, size)
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, fmt.Errorf("reading git object for %s: %w", p, err)
		}
		// Consume trailing LF written after each blob by cat-file --batch.
		if _, err := r.ReadByte(); err != nil {
			return nil, fmt.Errorf("reading cat-file delimiter for %s: %w", p, err)
		}
		blobs[p] = buf
	}
	return blobs, nil
}

// isForbiddenPath rejects secret, environment, capture, and private key files even if force-added.
func isForbiddenPath(p string) bool {
	p = strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(p), "\\", "/"), "./")
	if p == "" {
		return false
	}
	base := strings.ToLower(path.Base(p))
	if base == ".env" || (strings.HasPrefix(base, ".env.") && base != ".env.example") {
		return true
	}
	lower := strings.ToLower(p)
	if strings.HasPrefix(lower, "secrets/") || strings.Contains(lower, "/secrets/") {
		return true
	}
	if strings.HasPrefix(lower, "captures/") || strings.Contains(lower, "/captures/") {
		return true
	}
	switch strings.ToLower(path.Ext(base)) {
	case ".pem", ".key", ".p12", ".pfx", ".jks":
		return true
	}
	return false
}

// scanIndex checks file contents as git will commit them, not the working copy.
func scanIndex(stagedOnly bool) (int, error) {
	var cmd *exec.Cmd
	if stagedOnly {
		cmd = exec.Command("git", "diff", "--cached", "--name-only", "--diff-filter=ACMR", "-z")
	} else {
		cmd = exec.Command("git", "ls-files", "-z")
	}
	list, err := gitOut(cmd)
	if err != nil {
		return 0, err
	}
	found := 0
	var pathsToRead []string
	for _, p := range strings.Split(strings.TrimRight(string(list), "\x00"), "\x00") {
		if p == "" || p == "go.sum" {
			continue
		}
		if isForbiddenPath(p) {
			fmt.Printf("%s: forbidden secret/capture/key file\n", p)
			found++
			continue
		}
		pathsToRead = append(pathsToRead, p)
	}
	blobs, err := readIndexBlobs(pathsToRead)
	if err != nil {
		return 0, err
	}
	for _, p := range pathsToRead {
		content := blobs[p]
		if bytes.IndexByte(content, 0) >= 0 {
			fmt.Printf("%s: binary file, check it by hand\n", p)
			found++
			continue
		}
		for i, line := range strings.Split(string(content), "\n") {
			for _, kind := range check(line) {
				fmt.Printf("%s:%d: %s\n", p, i+1, kind)
				found++
			}
		}
	}
	return found, nil
}

// scanHistory checks every commit's author, message and added lines.
func scanHistory() (int, error) {
	const marker = "\x01"
	out, err := gitOut(exec.Command("git", "log", "--all", "-p", "--no-color", "--format=\x01%h%n%an <%ae>%n%cn <%ce>%n%B", "--", ".", ":(exclude)go.sum"))
	if err != nil {
		return 0, err
	}
	commit, found, inDiff := "", 0, false
	for _, line := range strings.Split(string(out), "\n") {
		if rest, ok := strings.CutPrefix(line, marker); ok {
			commit, inDiff = rest, false
			continue
		}
		if strings.HasPrefix(line, "diff --git ") {
			inDiff = true
		}
		if inDiff && strings.HasPrefix(line, "+++ b/") {
			if p := strings.TrimPrefix(line, "+++ b/"); isForbiddenPath(p) {
				fmt.Printf("commit %s: forbidden file %s\n", commit, p)
				found++
			}
			continue
		}
		if inDiff && !strings.HasPrefix(line, "+") {
			continue
		}
		for _, kind := range check(line) {
			fmt.Printf("commit %s: %s\n", commit, kind)
			found++
		}
	}
	return found, nil
}

func main() {
	staged := flag.Bool("staged", false, "check only staged files")
	history := flag.Bool("history", false, "check every commit instead of the current files")
	flag.Parse()

	var found int
	var err error
	if *history {
		found, err = scanHistory()
	} else {
		found, err = scanIndex(*staged)
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "privacycheck:", err)
		os.Exit(2)
	}
	if found > 0 {
		fmt.Fprintf(os.Stderr, "privacycheck: %d finding(s). Use documentation addresses instead, see CLAUDE.md.\n", found)
		os.Exit(1)
	}
}
