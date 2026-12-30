package audit

import (
	"strings"

	"golang.org/x/net/html"
)

const (
	robotsMetaName   = "robots"
	robotsNoneToken  = "none"
	robotsMaxSnippet = "max-snippet"
)

// XRobotsRules holds parsed robots directives per agent, with "*" as the
// wildcard. Used for both X-Robots-Tag headers and meta robots tags.
type XRobotsRules map[string]map[string]bool

// ParseXRobotsTag parses X-Robots-Tag header values, including the
// per-crawler form "X-Robots-Tag: GPTBot: noindex".
func ParseXRobotsTag(values []string) XRobotsRules {
	rules := XRobotsRules{}
	add := func(agent, tokens string) {
		set := rules[agent]
		if set == nil {
			set = map[string]bool{}
			rules[agent] = set
		}
		for _, token := range strings.Split(tokens, ",") {
			if t := strings.TrimSpace(strings.ToLower(token)); t != "" {
				set[t] = true
			}
		}
	}
	for _, header := range values {
		agent := pageCrawler
		for _, part := range strings.Split(header, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}
			// Known colon-valued directives are generic, not agent groups.
			if name, tokens, ok := strings.Cut(part, ":"); ok && strings.TrimSpace(tokens) != "" && !strings.ContainsAny(name, " /=") {
				if isRobotsDirective(strings.ToLower(name)) {
					agent = pageCrawler
					add(agent, part)
					continue
				}
				agent = strings.ToLower(strings.TrimSpace(name))
				part = tokens
			}
			add(agent, part)
		}
	}
	return rules
}

func isRobotsDirective(name string) bool {
	switch name {
	case robotsMaxSnippet, "max-image-preview", "max-video-preview", "unavailable_after", "noindex", "nofollow", robotsNoneToken, "index", "follow", "noarchive", "nosnippet", "noimageindex", "notranslate", "indexifembedded":
		return true
	}
	return false
}

// ParseMetaRobots extracts per-agent robots meta directives from HTML:
// <meta name="robots"> maps to "*", <meta name="GPTBot"> to "gptbot".
// Only agent-looking names are recorded.
func ParseMetaRobots(rawHTML string) XRobotsRules {
	rules := XRobotsRules{}
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		return rules
	}
	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode && strings.EqualFold(n.Data, "meta") {
			name, content := "", ""
			for _, a := range n.Attr {
				switch strings.ToLower(a.Key) {
				case "name":
					name = strings.ToLower(strings.TrimSpace(a.Val))
				case "content":
					content = a.Val
				}
			}
			if isRobotsAgentName(name) && strings.TrimSpace(content) != "" {
				if name == robotsMetaName {
					name = pageCrawler
				}
				set := rules[name]
				if set == nil {
					set = map[string]bool{}
					rules[name] = set
				}
				for _, token := range strings.Split(content, ",") {
					if t := strings.TrimSpace(strings.ToLower(token)); t != "" {
						set[t] = true
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(doc)
	return rules
}

// isRobotsAgentName accepts "robots", table bot names (lowercased) and
// bot-like suffixes for crawlers not yet in the table.
func isRobotsAgentName(name string) bool {
	if name == pageCrawler || name == robotsMetaName {
		return true
	}
	for _, b := range Bots {
		if strings.ToLower(b.Name) == name {
			return true
		}
	}
	return strings.Contains(name, "bot") || strings.Contains(name, "agent") || strings.Contains(name, "user") || strings.Contains(name, "extended")
}

// NoIndexFor combines generic and agent-specific directives: index cannot
// cancel a noindex directive from either source. "none" is documented by
// Google as equivalent to noindex, nofollow.
func (r XRobotsRules) NoIndexFor(agent string) bool {
	blocked := func(set map[string]bool) bool {
		return set["noindex"] || set["none"]
	}
	return blocked(r[pageCrawler]) || blocked(r[strings.ToLower(agent)])
}
