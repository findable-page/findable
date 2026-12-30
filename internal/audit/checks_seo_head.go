package audit

import (
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"
)

var (
	langTagRegex    = regexp.MustCompile(`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`)
	hreflangRegex   = regexp.MustCompile(`(?i)^(x-default|[a-z]{2,3}(-[a-z]{4})?(-([a-z]{2}|\d{3}))?)$`)
	maxScaleRegex   = regexp.MustCompile(`maximum-scale=(\d+(?:\.\d+)?)`)
	charsetTagRegex = regexp.MustCompile(`(?i)<meta[^>]+charset|http-equiv=["']?content-type`)
)

func seoHead(l *checkList, s *PageSignals) {
	seoCanonicalQuality(l, s)
	seoRobotsDirectives(l, s)
	seoSingletons(l, s)
	seoURLShape(l, s)
	seoBrandAssets(l, s)
	seoViewportAndLang(l, s)
	seoHreflang(l, s)
	seoCharsetPlacement(l, s)
}

func linkTags(s *PageSignals, rel string) []TagInfo {
	var out []TagInfo
	for _, t := range s.Tags["link"] {
		for _, token := range strings.Fields(strings.ToLower(t.Attrs["rel"])) {
			if token == rel {
				out = append(out, t)
				break
			}
		}
	}
	return out
}

func metaTags(s *PageSignals, name string) []string {
	var out []string
	for _, t := range s.Tags["meta"] {
		if strings.ToLower(strings.TrimSpace(t.Attrs["name"])) == name {
			out = append(out, strings.TrimSpace(t.Attrs["content"]))
		}
	}
	return out
}

func firstHref(tags []TagInfo) string {
	for _, t := range tags {
		if href := strings.TrimSpace(t.Attrs["href"]); href != "" {
			return href
		}
	}
	return ""
}

func pagePathKey(u *url.URL) string {
	return strings.ToLower(u.Host) + strings.TrimSuffix(u.Path, "/")
}

func seoCanonicalQuality(l *checkList, s *PageSignals) {
	canonical := firstHref(linkTags(s, "canonical"))
	if canonical == "" {
		l.skip("canonical_self", "No canonical to compare with this page")
		l.skip("canonical_absolute", "No canonical to validate")
		return
	}
	target, err := url.Parse(canonical)
	canonSel := "head > link[rel=canonical]"
	if tags := linkTags(s, "canonical"); len(tags) > 0 && tags[0].Selector != "" {
		canonSel = tags[0].Selector
	}
	switch {
	case s.URL == nil || (s.URL.Scheme != "http" && s.URL.Scheme != "https"):
		l.skip("canonical_self", "No page URL to compare the canonical with (local file)")
	case err == nil && pagePathKey(s.URL.ResolveReference(target)) == pagePathKey(s.URL):
		l.add("canonical_self", "Canonical points to this page", true)
	default:
		l.addEv("canonical_self", "Canonical points elsewhere: "+canonical, false, evidence(canonSel, canonical))
	}
	l.addEv("canonical_absolute", "Canonical is an absolute URL", err == nil && target.IsAbs(), evidence(canonSel, canonical))
}

func robotsTokens(s *PageSignals) map[string]bool {
	tokens := map[string]bool{}
	for _, content := range metaTags(s, "robots") {
		for _, token := range strings.Split(strings.ToLower(content), ",") {
			tokens[strings.TrimSpace(token)] = true
		}
	}
	return tokens
}

// robotsBlocksIndex reports whether robots meta tokens block indexing:
// noindex directly, or none (documented as noindex, nofollow).
func robotsBlocksIndex(s *PageSignals) bool {
	tokens := robotsTokens(s)
	return tokens["noindex"] || tokens["none"]
}

// robotsBlocksSnippet treats max-snippet:0 like nosnippet. Every robots tag
// must be inspected because a later unlimited value cannot override a zero.
func robotsBlocksSnippet(s *PageSignals) bool {
	if lowerContainsAny(s.RobotsMeta, "nosnippet") {
		return true
	}
	for _, content := range metaTags(s, robotsMetaName) {
		for _, token := range strings.Split(strings.ToLower(content), ",") {
			name, value, ok := strings.Cut(strings.TrimSpace(token), ":")
			if !ok || strings.TrimSpace(name) != robotsMaxSnippet {
				continue
			}
			limit, err := strconv.Atoi(strings.TrimSpace(value))
			if err == nil && limit == 0 {
				return true
			}
		}
	}
	return false
}

func seoRobotsDirectives(l *checkList, s *PageSignals) {
	tokens := robotsTokens(s)
	conflict := (tokens["index"] && (tokens["noindex"] || tokens["none"])) || (tokens["follow"] && (tokens["nofollow"] || tokens["none"]))
	l.add("meta_robots_conflict", "Robots meta directives do not contradict each other", !conflict)
	l.add("robots_nofollow", "Page does not nofollow all its links via robots meta", !tokens["nofollow"] && !tokens[robotsNoneToken])
	seoSnippetDirectives(l, s)
}

func robotsDirectiveValues(s *PageSignals) map[string]string {
	values := map[string]string{}
	for _, content := range metaTags(s, "robots") {
		for _, token := range strings.Split(strings.ToLower(content), ",") {
			if key, value, found := strings.Cut(strings.TrimSpace(token), ":"); found {
				values[strings.TrimSpace(key)] = strings.TrimSpace(value)
			}
		}
	}
	return values
}

// seoSnippetDirectives flags caps that keep a page out of AI Overview and rich
// snippet candidates. Omitted directives keep Google's defaults, so only
// explicitly restrictive values fail; large is the only max-image-preview
// value that allows full-width preview cards.
func seoSnippetDirectives(l *checkList, s *PageSignals) {
	values := robotsDirectiveValues(s)
	var restrictive []string
	for _, directive := range []string{robotsMaxSnippet, "max-video-preview"} {
		if v, ok := values[directive]; ok && v != "-1" {
			restrictive = append(restrictive, directive+":"+v)
		}
	}
	if v, ok := values["max-image-preview"]; ok && v != "large" {
		restrictive = append(restrictive, "max-image-preview:"+v)
	}
	if len(restrictive) == 0 {
		l.add("meta_robots_snippet_directives", "Robots meta does not restrict snippets (optimal: max-snippet:-1, max-image-preview:large, max-video-preview:-1)", true)
		return
	}
	l.add("meta_robots_snippet_directives", "Robots meta restricts snippets: "+strings.Join(restrictive, ", "), false)
}

func seoSingletons(l *checkList, s *PageSignals) {
	titles := 0
	for _, t := range s.Tags["title"] {
		if t.InHead {
			titles++
		}
	}
	l.add("title_single", fmt.Sprintf("%d title tag(s) in head (exactly 1 expected)", titles), titles <= 1)
	descriptions := len(metaTags(s, "description"))
	l.add("desc_single", fmt.Sprintf("%d meta description tag(s) (exactly 1 expected)", descriptions), descriptions <= 1)
}

func seoURLShape(l *checkList, s *PageSignals) {
	if s.URL == nil {
		return
	}
	requestURI := s.URL.RequestURI()
	l.add("url_length", fmt.Sprintf("URL path and query are %d characters (100 or fewer recommended)", len(requestURI)), len(requestURI) <= 100)

	params := 0
	for _, pair := range strings.Split(s.URL.RawQuery, "&") {
		if pair != "" {
			params++
		}
	}
	l.add("url_query_params", fmt.Sprintf("%d query parameter(s) in URL (2 or fewer recommended)", params), params <= 2)

	depth := 0
	for _, segment := range strings.Split(s.URL.Path, "/") {
		if segment != "" {
			depth++
		}
	}
	l.add("url_depth", fmt.Sprintf("URL is %d level(s) deep (5 or fewer recommended)", depth), depth <= 5)
}

func seoBrandAssets(l *checkList, s *PageSignals) {
	l.add("favicon", "Favicon link found", firstHref(linkTags(s, "icon")) != "")
}

func seoViewportAndLang(l *checkList, s *PageSignals) {
	if viewport := strings.ToLower(strings.ReplaceAll(s.Viewport, " ", "")); viewport == "" {
		l.skip("viewport_device_width", "No viewport to validate")
		l.skip("viewport_scalable", "No viewport to validate")
	} else {
		l.add("viewport_device_width", "Viewport sets width=device-width", strings.Contains(viewport, "width=device-width"))
		l.add("viewport_scalable", "Viewport does not block pinch zoom", !blocksZoom(viewport))
	}
	if s.Lang == "" {
		l.skip("lang_valid", "No lang attribute to validate")
		return
	}
	l.add("lang_valid", fmt.Sprintf("HTML lang %q is a valid language tag", s.Lang), langTagRegex.MatchString(s.Lang))
}

func blocksZoom(viewport string) bool {
	if strings.Contains(viewport, "user-scalable=no") || strings.Contains(viewport, "user-scalable=0") {
		return true
	}
	if m := maxScaleRegex.FindStringSubmatch(viewport); m != nil {
		scale, _ := strconv.ParseFloat(m[1], 64)
		return scale < 2
	}
	return false
}

func seoHreflang(l *checkList, s *PageSignals) {
	invalid, relative, total := 0, 0, 0
	var badCode, badURL []Evidence
	for _, t := range linkTags(s, "alternate") {
		code := strings.TrimSpace(t.Attrs["hreflang"])
		if code == "" {
			continue
		}
		total++
		if !hreflangRegex.MatchString(code) {
			invalid++
			badCode = append(badCode, evidence(t.Selector, code))
		}
		if href := strings.ToLower(strings.TrimSpace(t.Attrs["href"])); !strings.HasPrefix(href, "http://") && !strings.HasPrefix(href, "https://") {
			relative++
			badURL = append(badURL, evidence(t.Selector, href))
		}
	}
	if total == 0 {
		l.skip("hreflang_valid", "No hreflang annotations to validate")
		l.skip("hreflang_absolute", "No hreflang annotations to validate")
		return
	}
	l.addEv("hreflang_valid", fmt.Sprintf("%d of %d hreflang codes are invalid", invalid, total), invalid == 0, badCode...)
	l.addEv("hreflang_absolute", fmt.Sprintf("%d of %d hreflang URLs are not absolute", relative, total), relative == 0, badURL...)
}

func seoCharsetPlacement(l *checkList, s *PageSignals) {
	if !charsetTagRegex.MatchString(s.RawHTML) {
		l.skip("charset_early", "No charset declaration to place")
		return
	}
	head := s.RawHTML
	if len(head) > 1024 {
		head = head[:1024]
	}
	l.add("charset_early", "Charset declared within the first 1024 bytes", charsetTagRegex.MatchString(head))
}
