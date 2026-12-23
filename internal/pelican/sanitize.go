package pelican

import (
	"regexp"
	"strings"
	"unicode/utf8"

	xhtml "golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

var (
	safeHTMLAttrValRe = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,32}$`)
	cssBehaviorRe     = regexp.MustCompile(`(?i)(?:behavior|-moz-binding)\s*:[^;}]*;?`)
	cssCloseStyleRe   = regexp.MustCompile(`(?i)</style`)
	cssUnsafeSchemeRe = regexp.MustCompile(`(?i)(?:https?:|javascript:|vbscript:)`)
)

// blockedElements are stripped completely (including their subtrees) from
// sandboxed Pelican HTML documents.
var blockedElements = map[string]bool{
	"iframe":        true,
	"fencedframe":   true,
	"object":        true,
	"embed":         true,
	"applet":        true,
	"base":          true,
	"form":          true,
	"frame":         true,
	"frameset":      true,
	"portal":        true,
	"noframes":      true,
	"noembed":       true,
	"plaintext":     true,
	"isindex":       true,
	"noscript":      true,
	"xmp":           true,
	"math":          true,
	"foreignobject": true,
	"template":      true,
	"textarea":      true,
	"audio":         true,
	"video":         true,
	"source":        true,
	"track":         true,
	"picture":       true,
	"keygen":        true,
	"param":         true,
	"marquee":       true,
	"bgsound":       true,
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
	"form":        true,
	"base":        true,
}

var urlBearingAttrs = map[string]bool{
	"href":       true,
	"src":        true,
	"action":     true,
	"formaction": true,
	"poster":     true,
	"data":       true,
	"cite":       true,
	"profile":    true,
	"icon":       true,
}

var allowedXMLNS = map[string]bool{
	"http://www.w3.org/2000/svg":           true,
	"https://www.w3.org/2000/svg":          true,
	"http://www.w3.org/1999/xlink":         true,
	"https://www.w3.org/1999/xlink":        true,
	"http://www.w3.org/1999/xhtml":         true,
	"https://www.w3.org/1999/xhtml":        true,
	"http://www.w3.org/xml/1998/namespace": true,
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
// and SVG namespaces, renders a canonical document with StrictCSP placed as the
// very first element inside an attribute-free <head>, and re-parses the output
// to fail closed against any serialization/mXSS discrepancy.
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
	// Defense-in-depth invariant: our exact CSP meta must immediately follow <head>
	// AND re-parsing the serialized output must preserve every security invariant.
	if !strings.Contains(out, "<head>"+cspMeta) || !verifyRenderedDOM(out, StrictCSP) {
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
				if hasAnyAttr(c, "src", "href", "data", "srcdoc", "action") || subtreeHasExternalEvidence(c) {
					*extStripped = true
				}
				parent.RemoveChild(c)
				c = next
				continue
			}
			if smilAnimTags[tag] && isBlockedAnimTarget(c) {
				*extStripped = true
				parent.RemoveChild(c)
				c = next
				continue
			}
			switch tag {
			case "meta":
				if c.Namespace != "" || hasAnyAttr(c, "http-equiv", "scheme") {
					if hasMetaExternalHint(c) {
						*extStripped = true
					}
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

			// In SVG foreign content, <style>, <script>, <title>, and <desc> are NOT
			// HTML rawtext elements — they parse nested elements (including HTML
			// integration points like <foreignObject><iframe>/<meta refresh>).
			// Strip all non-TextNode children inside these elements in ALL namespaces.
			switch tag {
			case "style":
				for tc := c.FirstChild; tc != nil; {
					tnext := tc.NextSibling
					if tc.Type != xhtml.TextNode {
						if tc.Type == xhtml.ElementNode {
							*extStripped = true
						}
						c.RemoveChild(tc)
						tc = tnext
						continue
					}
					cleaned, changed := sanitizeCSS(tc.Data)
					if changed {
						*extStripped = true
						tc.Data = cleaned
					}
					tc = tnext
				}
			case "script", "title", "desc":
				for tc := c.FirstChild; tc != nil; {
					tnext := tc.NextSibling
					if tc.Type != xhtml.TextNode {
						if tc.Type == xhtml.ElementNode {
							*extStripped = true
						}
						c.RemoveChild(tc)
						tc = tnext
						continue
					}
					tc = tnext
				}
			default:
				walkSanitize(c, extStripped)
			}
		}
		c = next
	}
}

func subtreeHasExternalEvidence(n *xhtml.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == xhtml.ElementNode {
			if hasAnyAttr(c, "src", "href", "data", "srcdoc", "action", "formaction") || hasMetaExternalHint(c) {
				return true
			}
		}
		if subtreeHasExternalEvidence(c) {
			return true
		}
	}
	return false
}

func hasMetaExternalHint(n *xhtml.Node) bool {
	if !strings.EqualFold(n.Data, "meta") {
		return false
	}
	for _, a := range n.Attr {
		k := strings.ToLower(a.Key)
		if k == "http-equiv" && strings.EqualFold(strings.TrimSpace(a.Val), "refresh") {
			return true
		}
		if k == "content" && cssUnsafeSchemeRe.MatchString(a.Val) {
			return true
		}
	}
	return false
}

func isBlockedAnimTarget(n *xhtml.Node) bool {
	for _, a := range n.Attr {
		if strings.EqualFold(a.Key, "attributename") {
			target := normalizeURLControlChars(a.Val)
			if idx := strings.LastIndexByte(target, ':'); idx >= 0 {
				target = target[idx+1:]
			}
			if urlBearingAttrs[target] || blockedAttrs[target] || strings.HasPrefix(target, "on") {
				return true
			}
		}
	}
	return false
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

func isXMLNSAttr(a xhtml.Attribute, lowerKey string) bool {
	return strings.EqualFold(a.Namespace, "xmlns") || (a.Namespace == "" && (lowerKey == "xmlns" || strings.HasPrefix(lowerKey, "xmlns:")))
}

func sanitizeElementAttrs(n *xhtml.Node, tag string, extStripped *bool) {
	if len(n.Attr) == 0 {
		return
	}
	kept := n.Attr[:0]
	isAnim := smilAnimTags[tag]
	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		// Keep only standard XML/SVG/XLink/XHTML namespace declarations.
		if isXMLNSAttr(a, key) {
			if allowedXMLNS[normalizeURLControlChars(a.Val)] {
				kept = append(kept, a)
			} else {
				*extStripped = true
			}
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
			} else if mightContainCSSURL(a.Val) {
				if cleaned, changed := sanitizeCSS(a.Val); changed {
					*extStripped = true
					a.Val = cleaned
				}
			}
		}
		if a.Namespace == "" && key == "style" {
			cleaned, changed := sanitizeCSS(a.Val)
			if changed {
				*extStripped = true
				a.Val = cleaned
			}
		} else if mightContainCSSURL(a.Val) {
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

func mightContainCSSURL(val string) bool {
	if len(val) < 4 {
		return false
	}
	lower := strings.ToLower(val)
	if strings.Contains(lower, "url(") || strings.Contains(lower, "image-set(") {
		return true
	}
	if strings.ContainsRune(val, '\\') || strings.Contains(val, "/*") {
		dec := strings.ToLower(decodeCSSEscapes(stripCSSComments(val)))
		return strings.Contains(dec, "url(") || strings.Contains(dec, "image-set(")
	}
	return false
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

// verifyRenderedDOM re-parses the serialized HTML document with the WHATWG
// HTML5 parser and confirms every security invariant still holds after
// serialization (defeating mXSS / foreign-content re-parse differentials).
func verifyRenderedDOM(out, expectedCSP string) bool {
	root, err := xhtml.Parse(strings.NewReader(out))
	if err != nil || root == nil {
		return false
	}
	var head *xhtml.Node
	var cspNode *xhtml.Node
	seenCSP := false
	cspCount := 0
	ok := true

	var walk func(*xhtml.Node)
	walk = func(n *xhtml.Node) {
		if !ok {
			return
		}
		if n.Type == xhtml.ElementNode {
			tag := strings.ToLower(n.Data)
			if blockedElements[tag] || tag == "link" {
				ok = false
				return
			}
			if smilAnimTags[tag] && isBlockedAnimTarget(n) {
				ok = false
				return
			}
			switch tag {
			case "head":
				if head == nil {
					head = n
					if n.Namespace != "" || len(n.Attr) != 0 {
						ok = false
						return
					}
					fc := n.FirstChild
					if fc == nil || fc.Type != xhtml.ElementNode || fc.Namespace != "" || !strings.EqualFold(fc.Data, "meta") {
						ok = false
						return
					}
					var httpEquiv, content string
					for _, a := range fc.Attr {
						switch strings.ToLower(a.Key) {
						case "http-equiv":
							httpEquiv = a.Val
						case "content":
							content = a.Val
						}
					}
					if !strings.EqualFold(httpEquiv, "Content-Security-Policy") || content != expectedCSP {
						ok = false
						return
					}
					cspNode = fc
				}
			case "meta":
				if n == cspNode {
					seenCSP = true
					cspCount++
				} else if n.Namespace != "" || hasAnyAttr(n, "http-equiv", "scheme") {
					ok = false
					return
				}
			case "script":
				if !seenCSP || hasAnyAttr(n, "src", "href") || isBlockedScriptType(n) {
					ok = false
					return
				}
				for tc := n.FirstChild; tc != nil; tc = tc.NextSibling {
					if tc.Type != xhtml.TextNode {
						ok = false
						return
					}
				}
			case "style":
				for tc := n.FirstChild; tc != nil; tc = tc.NextSibling {
					if tc.Type != xhtml.TextNode {
						ok = false
						return
					}
					if _, dirty := sanitizeCSS(tc.Data); dirty {
						ok = false
						return
					}
				}
			case "title", "desc":
				for tc := n.FirstChild; tc != nil; tc = tc.NextSibling {
					if tc.Type != xhtml.TextNode {
						ok = false
						return
					}
				}
			}
			for _, a := range n.Attr {
				key := strings.ToLower(a.Key)
				if isXMLNSAttr(a, key) {
					if !allowedXMLNS[normalizeURLControlChars(a.Val)] {
						ok = false
						return
					}
					continue
				}
				if blockedAttrs[key] {
					ok = false
					return
				}
				if urlBearingAttrs[key] && isUnsafeURLValue(a.Val) {
					ok = false
					return
				}
				if a.Namespace == "" && key == "style" {
					if _, dirty := sanitizeCSS(a.Val); dirty {
						ok = false
						return
					}
				} else if mightContainCSSURL(a.Val) {
					if _, dirty := sanitizeCSS(a.Val); dirty {
						ok = false
						return
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return ok && head != nil && cspCount == 1
}

// sanitizeCSS strips @import rules, unsafe url()/image-set()/expression() calls,
// legacy behavior/-moz-binding directives, and </style breakouts while leaving
// honest local #fragment and raster data:image/ URLs untouched. It also detects
// CSS comment and hex-escape obfuscation (e.g. @\69mport, u\72l(...)).
func sanitizeCSS(css string) (string, bool) {
	if css == "" {
		return css, false
	}
	norm := strings.ToLower(decodeCSSEscapes(stripCSSComments(css)))
	if !hasDangerousCSSToken(norm) {
		return css, false
	}

	out, changed := sanitizeCSSDirect(css)

	// Re-check after stripping CSS comments and decoding CSS hex escapes so
	// obfuscated constructs (e.g. @\69mport/*x*/"..." or u\72l(...)) cannot slip past.
	deobf := decodeCSSEscapes(stripCSSComments(out))
	deobfClean, deobfChanged := sanitizeCSSDirect(deobf)
	if deobfChanged || cssUnsafeSchemeRe.MatchString(deobfClean) || cssCloseStyleRe.MatchString(deobfClean) {
		out = deobfClean
		for i := 0; i < 4 && (cssUnsafeSchemeRe.MatchString(out) || cssCloseStyleRe.MatchString(out)); i++ {
			out = cssUnsafeSchemeRe.ReplaceAllString(out, "")
			out = cssCloseStyleRe.ReplaceAllString(out, "")
		}
		changed = true
	}
	return out, changed
}

func hasDangerousCSSToken(lower string) bool {
	for _, tok := range []string{
		"@import",
		"url(",
		"image-set(",
		"expression(",
		"behavior",
		"-moz-binding",
		"</style",
		"http:",
		"https:",
		"javascript:",
		"vbscript:",
	} {
		if strings.Contains(lower, tok) {
			return true
		}
	}
	return false
}

func sanitizeCSSDirect(css string) (string, bool) {
	changed := false
	out := css

	if o, c := stripCSSAtImport(out); c {
		out = o
		changed = true
	}
	if o, c := replaceUnsafeCSSFuncs(out); c {
		out = o
		changed = true
	}
	if cssBehaviorRe.MatchString(out) {
		out = cssBehaviorRe.ReplaceAllString(out, "")
		changed = true
	}
	if cssCloseStyleRe.MatchString(out) {
		out = cssCloseStyleRe.ReplaceAllString(out, "")
		changed = true
	}
	return out, changed
}

func asciiLower(s string) string {
	b := make([]byte, len(s))
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		b[i] = c
	}
	return string(b)
}

func isCSSIdentByte(b byte) bool {
	return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_' || b == '-'
}

// stripCSSAtImport removes @import rules (including quote-adjacent @import"..."
// and URLs containing semicolons inside quoted strings).
func stripCSSAtImport(s string) (string, bool) {
	lower := asciiLower(s)
	if !strings.Contains(lower, "@import") {
		return s, false
	}
	var b strings.Builder
	b.Grow(len(s))
	changed := false
	i := 0
	for i < len(s) {
		if i+7 <= len(s) && lower[i:i+7] == "@import" {
			nextIdx := i + 7
			if nextIdx == len(s) || !isCSSIdentByte(s[nextIdx]) {
				changed = true
				// Skip through matching terminator ';' or '}' outside quotes/parens.
				j := nextIdx
				var quote byte
				depth := 0
				for j < len(s) {
					ch := s[j]
					if quote != 0 {
						if ch == '\\' && j+1 < len(s) {
							j += 2
							continue
						}
						if ch == quote {
							quote = 0
						}
						j++
						continue
					}
					if ch == '"' || ch == '\'' {
						quote = ch
						j++
						continue
					}
					if ch == '(' {
						depth++
						j++
						continue
					}
					if ch == ')' && depth > 0 {
						depth--
						j++
						continue
					}
					if depth == 0 && ch == ';' {
						j++
						break
					}
					if depth == 0 && ch == '}' {
						break
					}
					j++
				}
				i = j
				continue
			}
		}
		b.WriteByte(s[i])
		i++
	}
	if !changed {
		return s, false
	}
	return b.String(), true
}

// replaceUnsafeCSSFuncs scans url(...), image-set(...), -webkit-image-set(...),
// and expression(...) with quote and parenthesis awareness.
func replaceUnsafeCSSFuncs(s string) (string, bool) {
	lower := asciiLower(s)
	if !strings.Contains(lower, "url(") && !strings.Contains(lower, "image-set(") && !strings.Contains(lower, "expression(") {
		return s, false
	}
	var b strings.Builder
	b.Grow(len(s))
	changed := false
	i := 0
	for i < len(s) {
		var fnName string
		var fnLen int
		switch {
		case i+4 <= len(s) && lower[i:i+4] == "url(" && (i == 0 || !isCSSIdentByte(s[i-1])):
			fnName, fnLen = "url", 4
		case i+10 <= len(s) && lower[i:i+10] == "image-set(" && (i == 0 || !isCSSIdentByte(s[i-1])):
			fnName, fnLen = "image-set", 10
		case i+18 <= len(s) && lower[i:i+18] == "-webkit-image-set(" && (i == 0 || !isCSSIdentByte(s[i-1])):
			fnName, fnLen = "image-set", 18
		case i+11 <= len(s) && lower[i:i+11] == "expression(" && (i == 0 || !isCSSIdentByte(s[i-1])):
			fnName, fnLen = "expression", 11
		}
		if fnName == "" {
			b.WriteByte(s[i])
			i++
			continue
		}

		// Find matching ')' respecting quotes and nested parens.
		j := i + fnLen
		depth := 1
		var quote byte
		for j < len(s) && depth > 0 {
			ch := s[j]
			if quote != 0 {
				if ch == '\\' && j+1 < len(s) {
					j += 2
					continue
				}
				if ch == quote {
					quote = 0
				}
				j++
				continue
			}
			if ch == '"' || ch == '\'' {
				quote = ch
				j++
				continue
			}
			if ch == '(' {
				depth++
			} else if ch == ')' {
				depth--
			}
			j++
		}
		if depth != 0 {
			// Unclosed function call: neutralize defensively.
			b.WriteString("none")
			changed = true
			i = j
			continue
		}
		inner := s[i+fnLen : j-1]
		switch fnName {
		case "url":
			if isSafeCSSURLArg(inner) {
				b.WriteString(s[i:j])
			} else {
				b.WriteString("none")
				changed = true
			}
		case "image-set", "expression":
			// Pelican SVGs never need CSS image-set() or IE expression().
			b.WriteString("none")
			changed = true
		}
		i = j
	}
	if !changed {
		return s, false
	}
	return b.String(), true
}

func isSafeCSSURLArg(inner string) bool {
	trimmed := strings.TrimSpace(inner)
	if len(trimmed) >= 2 && ((trimmed[0] == '"' && trimmed[len(trimmed)-1] == '"') || (trimmed[0] == '\'' && trimmed[len(trimmed)-1] == '\'')) {
		trimmed = trimmed[1 : len(trimmed)-1]
	}
	norm := normalizeURLControlChars(decodeCSSEscapes(trimmed))
	if strings.HasPrefix(norm, "#") {
		return true
	}
	if strings.HasPrefix(norm, "data:image/") && !strings.HasPrefix(norm, "data:image/svg") {
		return true
	}
	return false
}

// stripCSSComments removes /* ... */ comments outside quoted strings (including
// unclosed trailing comments).
func stripCSSComments(s string) string {
	if !strings.Contains(s, "/*") {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	var quote byte
	for i := 0; i < len(s); {
		ch := s[i]
		if quote != 0 {
			if ch == '\\' && i+1 < len(s) {
				b.WriteString(s[i : i+2])
				i += 2
				continue
			}
			if ch == quote {
				quote = 0
			}
			b.WriteByte(ch)
			i++
			continue
		}
		if ch == '"' || ch == '\'' {
			quote = ch
			b.WriteByte(ch)
			i++
			continue
		}
		if ch == '/' && i+1 < len(s) && s[i+1] == '*' {
			end := strings.Index(s[i+2:], "*/")
			if end < 0 {
				break
			}
			i += 2 + end + 2
			continue
		}
		b.WriteByte(ch)
		i++
	}
	return b.String()
}

// decodeCSSEscapes decodes CSS Syntax Level 3 backslash escapes (\HHHHHH +
// optional whitespace, or \c) so obfuscated CSS keywords cannot evade inspection.
func decodeCSSEscapes(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}
	var b strings.Builder
	b.Grow(len(s))
	for i := 0; i < len(s); {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			i++
			continue
		}
		next := s[i+1]
		// Backslash + newline is a line continuation in CSS strings.
		if next == '\n' || next == '\f' {
			i += 2
			continue
		}
		if next == '\r' {
			if i+2 < len(s) && s[i+2] == '\n' {
				i += 3
			} else {
				i += 2
			}
			continue
		}
		if isHexByte(next) {
			val := rune(0)
			j := i + 1
			for j < len(s) && j < i+7 && isHexByte(s[j]) {
				val = (val << 4) | hexVal(s[j])
				j++
			}
			// CSS consumes one optional trailing whitespace after hex escape.
			if j < len(s) {
				switch s[j] {
				case ' ', '\t', '\n', '\f':
					j++
				case '\r':
					j++
					if j < len(s) && s[j] == '\n' {
						j++
					}
				}
			}
			if val == 0 || val > utf8.MaxRune || (val >= 0xD800 && val <= 0xDFFF) {
				val = utf8.RuneError
			}
			b.WriteRune(val)
			i = j
			continue
		}
		b.WriteByte(next)
		i += 2
	}
	return b.String()
}

func isHexByte(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

func hexVal(b byte) rune {
	switch {
	case b >= '0' && b <= '9':
		return rune(b - '0')
	case b >= 'a' && b <= 'f':
		return rune(b-'a') + 10
	default:
		return rune(b-'A') + 10
	}
}
