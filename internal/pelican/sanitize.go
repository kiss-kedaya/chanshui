package pelican

import (
	"regexp"
	"strings"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	safeHTMLAttrValRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)
	cssURLFuncRe      = regexp.MustCompile(`(?i)url\(\s*([^)]*)\)`)
)

// blockedElements are stripped completely (including their subtrees) from
// sandboxed Pelican HTML documents.
var blockedElements = map[string]bool{
	"iframe":    true,
	"object":    true,
	"embed":     true,
	"applet":    true,
	"base":      true,
	"form":      true,
	"frame":     true,
	"frameset":  true,
	"portal":    true,
	"noframes":  true,
	"noembed":   true,
	"plaintext": true,
	"isindex":   true,
	"noscript":  true,
	"xmp":       true,
	"math":      true,
}

var blockedAttrs = map[string]bool{
	"srcdoc":      true,
	"ping":        true,
	"background":  true,
	"codebase":    true,
	"manifest":    true,
	"archive":     true,
	"classid":     true,
	"longdesc":    true,
	"usemap":      true,
	"lowsrc":      true,
	"dynsrc":      true,
	"srcset":      true,
	"imagesrcset": true,
}

var urlBearingAttrs = map[string]bool{
	"href":       true,
	"src":        true,
	"action":     true,
	"formaction": true,
	"poster":     true,
	"data":       true,
	"cite":       true,
}

var smilAnimTags = map[string]bool{
	"animate":          true,
	"set":              true,
	"animatemotion":    true,
	"animatecolor":     true,
	"animatetransform": true,
}

// HardenHTML parses any HTML document (including already-persisted legacy rows)
// through the WHATWG HTML5 sanitizer, stripping dangerous tags/attributes and
// guaranteeing that StrictCSP is injected as the first child of an attribute-free
// <head> element before any script or markup. It fails closed to "" on error.
func HardenHTML(doc string) string {
	if strings.TrimSpace(doc) == "" {
		return ""
	}
	out, _, ok := sanitizeHTML5(doc)
	if !ok {
		return ""
	}
	return out
}

// sanitizeHTML5 parses doc with a spec-compliant WHATWG HTML5 parser, strips
// dangerous tags, external resource loaders, and unsafe URLs across both HTML
// and SVG namespaces, and renders a canonical document with StrictCSP placed as
// the very first element inside an attribute-free <head>.
func sanitizeHTML5(doc string) (string, bool, bool) {
	// Pre-parse guard against pathological multi-megabyte payloads.
	if len(doc) > MaxHTMLBytes*4 {
		return "", false, false
	}
	root, err := xhtml.Parse(strings.NewReader(doc))
	if err != nil || root == nil {
		return "", false, false
	}

	var htmlNode *xhtml.Node
	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xhtml.ElementNode && strings.EqualFold(c.Data, "html") {
			htmlNode = c
			break
		}
	}
	if htmlNode == nil {
		return "", false, false
	}

	var headNode *xhtml.Node
	for c := htmlNode.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xhtml.ElementNode && strings.EqualFold(c.Data, "head") {
			headNode = c
			break
		}
	}
	if headNode == nil {
		headNode = &xhtml.Node{
			Type:     xhtml.ElementNode,
			DataAtom: atom.Head,
			Data:     "head",
		}
		htmlNode.InsertBefore(headNode, htmlNode.FirstChild)
	}

	// Sanitize <html> attributes: keep only safe ASCII lang/dir.
	keptHTMLAttrs := make([]xhtml.Attribute, 0, 2)
	for _, a := range htmlNode.Attr {
		if a.Namespace != "" {
			continue
		}
		k := strings.ToLower(a.Key)
		if k != "lang" && k != "dir" {
			continue
		}
		v := strings.TrimSpace(a.Val)
		if safeHTMLAttrValRe.MatchString(v) {
			keptHTMLAttrs = append(keptHTMLAttrs, xhtml.Attribute{Key: k, Val: v})
		}
	}
	htmlNode.Attr = keptHTMLAttrs

	// Strip all attributes on <head> so no attribute value can ever swallow our CSP <meta>.
	headNode.Attr = nil

	extStripped := false
	walkSanitize(htmlNode, &extStripped)

	cspMeta := `<meta http-equiv="Content-Security-Policy" content="` + StrictCSP + `">`

	var buf strings.Builder
	buf.Grow(len(doc) + len(cspMeta) + 64)
	buf.WriteString("<!DOCTYPE html><html")
	for _, a := range htmlNode.Attr {
		buf.WriteByte(' ')
		buf.WriteString(a.Key)
		buf.WriteString(`="`)
		buf.WriteString(a.Val)
		buf.WriteByte('"')
	}
	buf.WriteByte('>')

	headRendered := false
	for c := htmlNode.FirstChild; c != nil; c = c.NextSibling {
		if c == headNode {
			buf.WriteString("<head>")
			buf.WriteString(cspMeta)
			for hc := headNode.FirstChild; hc != nil; hc = hc.NextSibling {
				if err := xhtml.Render(&buf, hc); err != nil {
					return "", extStripped, false
				}
			}
			buf.WriteString("</head>")
			headRendered = true
			continue
		}
		if err := xhtml.Render(&buf, c); err != nil {
			return "", extStripped, false
		}
	}
	if !headRendered {
		return "", extStripped, false
	}
	buf.WriteString("</html>")

	out := buf.String()
	// Defense-in-depth invariant: our exact CSP meta must immediately follow <head>.
	if !strings.Contains(out, "<head>"+cspMeta) {
		return "", extStripped, false
	}
	return out, extStripped, true
}

func walkSanitize(parent *xhtml.Node, extStripped *bool) {
	for c := parent.FirstChild; c != nil; {
		next := c.NextSibling
		switch c.Type {
		case xhtml.CommentNode:
			if strings.Contains(c.Data, "-->") || strings.Contains(c.Data, "--!>") {
				parent.RemoveChild(c)
			}
		case xhtml.ElementNode:
			tag := strings.ToLower(c.Data)
			if blockedElements[tag] {
				if hasAnyAttr(c, "src", "href", "data", "srcdoc", "action") {
					*extStripped = true
				}
				parent.RemoveChild(c)
				c = next
				continue
			}
			switch tag {
			case "meta":
				if hasAnyAttr(c, "http-equiv", "scheme") {
					parent.RemoveChild(c)
					c = next
					continue
				}
			case "link":
				if hasAnyAttr(c, "href", "imagesrcset") {
					*extStripped = true
				}
				parent.RemoveChild(c)
				c = next
				continue
			case "script":
				if hasAnyAttr(c, "src", "href") || isBlockedScriptType(c) {
					*extStripped = true
					parent.RemoveChild(c)
					c = next
					continue
				}
			case "head":
				c.Attr = nil
			}

			sanitizeElementAttrs(c, tag, extStripped)

			if tag == "style" {
				for tc := c.FirstChild; tc != nil; tc = tc.NextSibling {
					if tc.Type == xhtml.TextNode {
						cleaned, changed := sanitizeCSS(tc.Data)
						if changed {
							*extStripped = true
							tc.Data = cleaned
						}
					}
				}
			} else if tag != "script" {
				walkSanitize(c, extStripped)
			}
		}
		c = next
	}
}

func hasAnyAttr(n *xhtml.Node, names ...string) bool {
	for _, a := range n.Attr {
		k := strings.ToLower(a.Key)
		for _, target := range names {
			if k == target {
				return true
			}
		}
	}
	return false
}

func isBlockedScriptType(n *xhtml.Node) bool {
	for _, a := range n.Attr {
		if a.Namespace == "" && strings.EqualFold(a.Key, "type") {
			v := strings.ToLower(strings.TrimSpace(a.Val))
			if v == "importmap" || v == "speculationrules" {
				return true
			}
		}
	}
	return false
}

func sanitizeElementAttrs(n *xhtml.Node, tag string, extStripped *bool) {
	if len(n.Attr) == 0 {
		return
	}
	kept := n.Attr[:0]
	isAnim := smilAnimTags[tag]
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		// Always keep standard XML/SVG namespace declarations.
		if strings.EqualFold(a.Namespace, "xmlns") || (a.Namespace == "" && key == "xmlns") {
			kept = append(kept, a)
			continue
		}
		if blockedAttrs[key] {
			*extStripped = true
			continue
		}
		if urlBearingAttrs[key] {
			if isUnsafeURLValue(a.Val) {
				*extStripped = true
				continue
			}
		}
		if isAnim && (key == "to" || key == "from" || key == "values" || key == "by") {
			if containsUnsafeAnimURL(a.Val) {
				*extStripped = true
				a.Val = ""
			}
		}
		if a.Namespace == "" && key == "style" {
			cleaned, changed := sanitizeCSS(a.Val)
			if changed {
				*extStripped = true
				a.Val = cleaned
			}
		}
		kept = append(kept, a)
	}
	n.Attr = kept
}

// normalizeURLControlChars strips ASCII control/whitespace bytes (<= 0x20) so
// obfuscated schemes like "java\tscript:" or "\nhttps://" cannot slip past
// prefix checks.
func normalizeURLControlChars(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); i++ {
		if s[i] <= 0x20 {
			continue
		}
		b.WriteByte(s[i])
	}
	return strings.ToLower(b.String())
}

func isUnsafeURLValue(val string) bool {
	norm := normalizeURLControlChars(val)
	if norm == "" || strings.HasPrefix(norm, "#") {
		return false
	}
	if norm == "http://www.w3.org/2000/svg" || norm == "https://www.w3.org/2000/svg" ||
		norm == "http://www.w3.org/1999/xlink" || norm == "https://www.w3.org/1999/xlink" {
		return false
	}
	if strings.HasPrefix(norm, "data:image/") && !strings.HasPrefix(norm, "data:image/svg") {
		return false
	}
	// Reject all external schemes, scriptable schemes, and relative URLs
	// (single-file inline SVG artworks only need #fragment or raster data:image/).
	return true
}

func containsUnsafeAnimURL(val string) bool {
	norm := normalizeURLControlChars(val)
	for _, bad := range []string{"https:", "http:", "//", "javascript:", "vbscript:", "ftp:", "data:text/html"} {
		if strings.Contains(norm, bad) {
			return true
		}
	}
	return false
}

func sanitizeCSS(css string) (string, bool) {
	changed := false
	out := css
	if cssImportRe.MatchString(out) {
		changed = true
		out = cssImportRe.ReplaceAllString(out, "")
	}
	if strings.Contains(strings.ToLower(out), "url(") {
		out = cssURLFuncRe.ReplaceAllStringFunc(out, func(m string) string {
			sub := cssURLFuncRe.FindStringSubmatch(m)
			if len(sub) < 2 {
				changed = true
				return "none"
			}
			inner := strings.TrimSpace(sub[1])
			inner = strings.Trim(inner, `"'`)
			norm := normalizeURLControlChars(inner)
			if strings.HasPrefix(norm, "#") {
				return m
			}
			if strings.HasPrefix(norm, "data:image/") && !strings.HasPrefix(norm, "data:image/svg") {
				return m
			}
			changed = true
			return "none"
		})
	}
	return out, changed
}
