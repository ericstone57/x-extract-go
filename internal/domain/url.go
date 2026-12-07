package domain

import (
	"net/url"
	"regexp"
	"strings"
)

var urlPattern = regexp.MustCompile(`https?://[^\s<>"']+`)

// ExtractURLs returns the distinct http(s) links in text, without trailing
// punctuation, in order of appearance.
func ExtractURLs(text string) []string {
	matches := urlPattern.FindAllString(text, -1)
	if len(matches) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(matches))
	urls := make([]string, 0, len(matches))
	for _, match := range matches {
		cleaned := strings.TrimRight(match, ".,;:!?)]}")
		if cleaned == "" || seen[cleaned] {
			continue
		}
		seen[cleaned] = true
		urls = append(urls, cleaned)
	}
	return urls
}

// CanonicalSourceURL normalizes a URL for source comparisons. When stripQuery
// is true, all query parameters are removed.
func CanonicalSourceURL(raw string, stripQuery bool) string {
	parsed, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.TrimRight(strings.TrimSpace(raw), "/")
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	parsed.Host = canonicalSourceHost(parsed.Host)
	parsed.Fragment = ""
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	if stripQuery {
		parsed.RawQuery = ""
	}
	return parsed.String()
}

// SameSourceURL reports whether two URLs refer to the same source post.
func SameSourceURL(left, right string) bool {
	left = strings.TrimSpace(left)
	right = strings.TrimSpace(right)
	if left == "" || right == "" {
		return false
	}
	if strings.TrimRight(left, "/") == strings.TrimRight(right, "/") {
		return true
	}
	return CanonicalSourceURL(left, false) == CanonicalSourceURL(right, false) ||
		CanonicalSourceURL(left, true) == CanonicalSourceURL(right, true)
}

// NormalizeSubmitURL canonicalizes a submitted URL for storage and dedup:
//   - normalizes scheme/host (e.g. twitter.com/mobile.x.com -> x.com, threads.net -> threads.com)
//   - strips fragments and trailing slashes
//   - strips tracking query parameters while keeping meaningful parameters
//     (e.g. ?v= on YouTube, ?single on Telegram)
func NormalizeSubmitURL(raw string) string {
	trimmed := strings.TrimSpace(raw)
	parsed, err := url.Parse(trimmed)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return trimmed
	}
	parsed.Scheme = strings.ToLower(parsed.Scheme)
	host := canonicalSourceHost(parsed.Hostname())
	if port := parsed.Port(); port != "" {
		parsed.Host = host + ":" + port
	} else {
		parsed.Host = host
	}
	parsed.Fragment = ""
	parsed.Path = strings.TrimRight(parsed.Path, "/")

	switch host {
	case "x.com", "instagram.com", "threads.com":
		// Share/tracking parameters (?s=20&t=..., ?igsh=...) do not identify the post.
		parsed.RawQuery = ""
	default:
		if parsed.RawQuery != "" {
			stripTrackingQuery(parsed)
		}
	}
	return parsed.String()
}

// EquivalentURLs returns the normalized URL plus legacy host aliases (such as
// twitter.com for x.com) so dedup matches older tasks already stored in queue.db.
func EquivalentURLs(raw string) []string {
	trimmed := strings.TrimSpace(raw)
	normalized := NormalizeSubmitURL(trimmed)
	seen := make(map[string]bool, 4)
	out := make([]string, 0, 4)
	add := func(u string) {
		if u != "" && !seen[u] {
			seen[u] = true
			out = append(out, u)
		}
	}
	add(normalized)
	add(trimmed)

	if parsed, err := url.Parse(normalized); err == nil && parsed.Host != "" {
		switch parsed.Hostname() {
		case "x.com":
			alt := *parsed
			alt.Host = "twitter.com"
			add(alt.String())
		case "threads.com":
			alt := *parsed
			alt.Host = "threads.net"
			add(alt.String())
		}
	}
	return out
}

func canonicalSourceHost(host string) string {
	host = strings.ToLower(host)
	host = strings.TrimPrefix(host, "www.")
	switch host {
	case "twitter.com", "mobile.twitter.com", "mobile.x.com":
		return "x.com"
	case "threads.net":
		return "threads.com"
	default:
		return host
	}
}

func stripTrackingQuery(u *url.URL) {
	q := u.Query()
	changed := false
	for key := range q {
		lower := strings.ToLower(key)
		if strings.HasPrefix(lower, "utm_") || lower == "fbclid" || lower == "gclid" || lower == "igsh" || lower == "igshid" {
			q.Del(key)
			changed = true
		}
	}
	if changed {
		u.RawQuery = q.Encode()
	}
}
