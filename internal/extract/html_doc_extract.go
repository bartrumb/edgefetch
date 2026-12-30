// Core full-document HTML extraction types, shared scanner tables, linear quote-aware HTML tag
// tokenization, block and comment strippers, and attribute / href resolution.
package extract

import (
	"net/url"
	"strings"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

// MaxHTMLBytes is how much of an HTML or XML page is read. The rest is ignored, so that a huge page costs a bounded time.
const MaxHTMLBytes = 2 * 1024 * 1024

const maxHTMLScanChars = MaxHTMLBytes

// FullExtractOptions configures full-fidelity HTML document extraction and Markdown finalization.
type FullExtractOptions struct {
	BaseURL             string   `json:"baseUrl,omitempty"`
	OnlyMainContent     bool     `json:"onlyMainContent,omitempty"`
	IncludeImages       bool     `json:"includeImages,omitempty"`
	IncludeTags         []string `json:"includeTags,omitempty"`
	ExcludeTags         []string `json:"excludeTags,omitempty"`
	MaxChars            int      `json:"maxChars,omitempty"`
	Offset              int      `json:"offset,omitempty"`
	RedactPII           bool     `json:"redactPii,omitempty"`
	AllowPdfPageMarkers bool     `json:"allowPdfPageMarkers,omitempty"`
	IsPDF               bool     `json:"isPdf,omitempty"`
	PreserveOriginMD    bool     `json:"preserveOriginMarkdown,omitempty"`
	IsFragment          bool     `json:"isFragment,omitempty"`
	// StripHiddenSubtrees removes hidden (hidden attr, display:none, aria-hidden, non-content role) subtrees even when
	// OnlyMainContent is false. Full-page extraction otherwise keeps them; fragments always strip them.
	StripHiddenSubtrees bool `json:"stripHiddenSubtrees,omitempty"`
	// SkipUniversalExtractors skips the universal declarative HTML extractor sweep (used when the caller already
	// dispatched a specific manifest route such as `textMode: html_document`).
	SkipUniversalExtractors bool `json:"skipUniversalExtractors,omitempty"`
	// SkipPlainText skips generating `Text` when the caller only needs `Markdown` and metadata.
	SkipPlainText bool `json:"skipPlainText,omitempty"`
}

// ExtractedDocumentFull holds the full-fidelity Markdown, metadata, links, images, branding,
// structured JSON-LD entities, and pagination state extracted from an HTML document.
type ExtractedDocumentFull struct {
	Title                    string           `json:"title,omitempty"`
	Description              string           `json:"description,omitempty"`
	Author                   string           `json:"author,omitempty"`
	PublishedTime            string           `json:"publishedTime,omitempty"`
	ModifiedTime             string           `json:"modifiedTime,omitempty"`
	SiteName                 string           `json:"siteName,omitempty"`
	WordCount                int              `json:"wordCount,omitempty"`
	Language                 string           `json:"language,omitempty"`
	Favicon                  string           `json:"favicon,omitempty"`
	OGImage                  string           `json:"ogImage,omitempty"`
	CanonicalURL             string           `json:"canonicalUrl,omitempty"`
	MarkdownAlternateURL     string           `json:"markdownAlternateUrl,omitempty"`
	RobotsMeta               string           `json:"robotsMeta,omitempty"`
	ExtractorID              string           `json:"extractorId,omitempty"`
	Records                  []map[string]any `json:"records,omitempty"`
	PreferRecordAvailability bool             `json:"preferRecordAvailability,omitempty"`
	Total                    *int             `json:"total,omitempty"`
	Returned                 *int             `json:"returned,omitempty"`
	NextCursor               string           `json:"nextCursor,omitempty"`
	InertiaHydrated          bool             `json:"inertiaHydrated,omitempty"`
	UnhydratedCSRShell       bool             `json:"unhydratedCsrShell,omitempty"`
	Authoritative            bool             `json:"authoritative,omitempty"`
	SkipOverlayEnrichment    bool             `json:"skipOverlayEnrichment,omitempty"`
	Markdown                 string           `json:"markdown"`
	RawSanitizedMarkdown     string           `json:"rawSanitizedMarkdown,omitempty"`
	Text                     string           `json:"text,omitempty"`
	Links                    []string         `json:"links"`
	Images                   []ImageInfo      `json:"images"`
	Branding                 BrandingProfile  `json:"branding"`
	StructuredData           []map[string]any `json:"structuredData,omitempty"`
	TotalChars               int              `json:"totalChars"`
	ReturnedChars            int              `json:"returnedChars"`
	Truncated                bool             `json:"truncated,omitempty"`
	NextOffset               *int             `json:"nextOffset,omitempty"`
}

var (
	urlOnlyTagAttrs = map[string]bool{
		"href": true, "src": true, "srcset": true,
		"data-src": true, "data-srcset": true, "data-lazy-src": true, "data-lazy-srcset": true,
		"data-original": true, "action": true, "poster": true,
	}

	codeLangAliases = map[string]string{
		"javascript":    "js",
		"mjs":           "js",
		"cjs":           "js",
		"typescript":    "ts",
		"py":            "python",
		"py3":           "python",
		"python3":       "python",
		"pycon":         "python",
		"pycon3":        "python",
		"default":       "python",
		"rs":            "rust",
		"golang":        "go",
		"sh":            "bash",
		"shell":         "bash",
		"shell-session": "bash",
		"zsh":           "bash",
		"console":       "bash",
		"terminal":      "bash",
		"doscon":        "cmd",
		"objc":          "objectivec",
		"yml":           "yaml",
		"md":            "markdown",
		"cs":            "csharp",
		"c++":           "cpp",
		"plaintext":     "",
		"plain":         "",
		"text":          "",
		"txt":           "",
		"none":          "",
		"nohighlight":   "",
		"output":        "",
	}

	fullDocVoidHTMLTags = map[string]bool{
		"area": true, "base": true, "br": true, "col": true, "embed": true,
		"hr": true, "img": true, "input": true, "link": true, "meta": true,
		"param": true, "source": true, "track": true, "wbr": true,
	}

	alwaysHiddenOrChromeClasses = map[string]bool{
		"sr-only":                               true,
		"visually-hidden":                       true,
		"screenreader-only":                     true,
		"hideme":                                true,
		"unitheader-banner":                     true,
		"js-comment-minimize":                   true,
		"js-comment-hide-button":                true,
		"js-suggestion-button-placeholder":      true,
		"js-clipboard-copy":                     true,
		"zeroclipboard-container":               true,
		"doc-anchor":                            true,
		"documentation-idlink":                  true,
		"documentation-examplebuttonscontainer": true,
		"documentation-exampleerror":            true,
		"headerlink":                            true,
		"pilcrow":                               true,
		"mw-editsection":                        true,
		"mw-editsection-bracket":                true,
		"mw-editsection-divider":                true,
		"sphinxsidebar":                         true,
		"katex-html":                            true,
		"mwe-math-fallback-image-inline":        true,
		"mwe-math-fallback-image-display":       true,
		"lnt":                                   true,
		"line-numbers-rows":                     true,
		"line-numbers-wrapper":                  true,
		"hljs-ln-numbers":                       true,
		"swiper-slide-duplicate":                true,
		"slick-cloned":                          true,
		"splide__slide--clone":                  true,
		"flickity-cloned":                       true,
		"glide__slide--clone":                   true,
		"owl-cloned":                            true,
		"dodo-service-include__error":           true,
	}

	nonContentRoles = map[string]bool{
		"navigation": true, "search": true, "banner": true, "contentinfo": true,
		"dialog": true, "alertdialog": true, "menu": true, "menubar": true, "toolbar": true,
	}

	pdfCompoundPrefixes = map[string]bool{
		"self": true, "multi": true, "cross": true, "non": true, "well": true,
		"high": true, "low": true, "long": true, "short": true, "full": true,
		"part": true, "real": true, "end": true, "one": true, "two": true,
		"three": true, "four": true, "five": true, "six": true, "ten": true,
		"all": true, "auto": true, "co": true, "over": true, "under": true,
		"hyper": true, "micro": true, "macro": true, "zero": true, "open": true,
		"closed": true, "right": true, "hand": true, "rule": true, "role": true,
		"user": true, "site": true, "host": true, "edge": true, "cloud": true,
	}

	blockCloseTags = map[string]bool{
		"p": true, "div": true, "section": true, "article": true, "main": true,
		"ul": true, "ol": true, "dl": true, "dd": true, "dt": true,
		"figure": true, "figcaption": true, "tr": true, "header": true, "details": true,
	}

	spaceCloseTags = map[string]bool{
		"span": true, "button": true, "label": true, "time": true, "td": true, "th": true, "select": true, "option": true,
	}

	reURLAmpOnly        = newLazyRegexp(`(?i)&(?:amp|#0*38|#x0*26);`)
	reBracketCiteNum    = newLazyRegexp(`\[\s+(\d{1,4})\s*\]`)
	reAuthorByPrefix    = newLazyRegexp(`(?i)^by\s+`)
	reAuthorURL         = newLazyRegexp(`(?i)\(?\s*https?://\S+\s*\)?`)
	reAuthorAnd         = newLazyRegexp(`(?i),?\s+and\s+`)
	reAuthorTrailDash   = newLazyRegexp(`\s*[-–—|]\s*$`)
	reSimpleSelector    = newLazyRegexp(`^([a-zA-Z][a-zA-Z0-9:-]*)?(?:#([a-zA-Z0-9_:-]+))?(?:\.([a-zA-Z0-9_:-]+))?$`)
	reLangIdent         = newLazyRegexp(`^[a-z0-9_+#-]{1,20}$`)
	reClassLang1        = newLazyRegexp(`(?i)\b(?:highlight-source-|language-|lang-|highlight-|syntax-|code-|brush:\s*)([a-zA-Z0-9_+#-]+)`)
	reClassLang2        = newLazyRegexp(`(?i)\b([a-zA-Z0-9_+#-]+)-(?:code|snippet)\b`)
	reClassLang3        = newLazyRegexp(`(?i)\bhljs\s+([a-zA-Z0-9_+#-]+)\b`)
	reClassRust         = newLazyRegexp(`(?i)\brust(?:-example-rendered)?\b`)
	reClassGoDoc        = newLazyRegexp(`\bDocumentation-exampleCode\b`)
	reHeadingEdit       = newLazyRegexp(`(?i)\s*\[\s*(?:edit|edit\s+source)(?:\s*\|\s*(?:edit|edit\s+source))?\s*\]\s*$`)
	reHeadingAddedIn    = newLazyRegexp(`(?i)\s+¶\s+(added in\s+\S+)$`)
	reHeadingPilcrowLnk = newLazyRegexp(`\s*\[[§¶#]\]\([^)]*\)\s*$`)
	reHeadingTrailSym   = newLazyRegexp(`\s+[§¶#]+$`)
	rePlaceholderMeta   = newLazyRegexp(`(?i)^(?:loading(?:\.{0,3})?|untitled|please wait(?:\.{0,3})?)$`)
	rePlaceholderHash   = newLazyRegexp(`^#[a-zA-Z_$][\w$]*(?:\.[\w$]+)+$`)
	reResponsiveShow    = newLazyRegexp(`(?i)\b(?:d-(?:sm|md|lg|xl|xxl)-(?:block|flex|inline|inline-block|grid|table)|(?:sm|md|lg|xl|2xl):(?:block|flex|inline|inline-block|grid|table))\b`)
	reStyleHidden       = newLazyRegexp(`(?i)(?:^|;)\s*(?:display\s*:\s*none\b|visibility\s*:\s*hidden\b|opacity\s*:\s*0(?:\.0+)?\s*(?:;|$)|font-size\s*:\s*0(?:px|em|rem|%|pt)?\s*(?:;|$))`)
	reWikiDisplayStyle  = newLazyRegexp(`(?s)^\{\\displaystyle\s+(.*)\}$`)
	reCommentCompanion  = newLazyRegexp(`(?is)<!--[\s\S]{0,600}?\bavailable as Markdown at\s+(/[A-Za-z0-9._~!$&'()*+,;=:@/%-]+\.md|https://[A-Za-z0-9._~!$&'()*+,;=:@/%-]+\.md)\b[\s\S]{0,600}?-->`)
	reYouTubeEmbed      = newLazyRegexp(`(?i)(?:youtube\.com|youtube-nocookie\.com)/embed/([A-Za-z0-9_-]{6,20})`)
	reTwitterDirect     = newLazyRegexp(`(?i)(?:twitter\.com|x\.com)/([A-Za-z0-9_]+)/status/(\d+)`)
	reTwitterWidget     = newLazyRegexp(`(?i)platform\.twitter\.com/embed/Tweet\.html\?[^"']*?\bid=(\d+)`)
	reBogusComment      = newLazyRegexp(`(?s)<\?[\s\S]{0,400}?\?>|<\?>`)
	reFeedbackForm      = newLazyRegexp(`(?i)was this (?:page )?helpful|did this help|page feedback`)
	reChromeButton      = newLazyRegexp(`(?i)^(?:menu|open menu|close menu|toggle (?:menu|navigation|sidebar|theme|color mode)|on this page|table of contents|copy(?:\s+(?:for llm|as markdown|page|code|link|markdown|item path|path|url|to clipboard|head branch name to clipboard))?|copied!?|view (?:as )?markdown|open in (?:chatgpt|claude|cursor|v0|perplexity|scira)|ask ai(?:\s+about\s+this\s+page)?|yes|no|skip|submit feedback|give feedback|report an issue|back to top|dark mode|light mode|see all|hide|hide comment|show more|show less|share|format|run|search(?:\.{0,3}|\s+(?:docs|documentation))?(?:\s*(?:⌘\s*k|ctrl(?:\s*\+\s*|\s+)?k|/))?)$`)
	reLazyPlaceholder   = newLazyRegexp(`(?i)(?:^|[/_-])placeholder(?:[-_]{1,2}[a-z0-9_-]+)?\.(?:png|gif|svg|webp|jpe?g|avif)(?:$|[?#])`)
	reTinyOrAvatar      = newLazyRegexp(`(?i)\b(?:avatar|gravatar|author[-_]?photo|author[-_]?image|1x1|pixel|spacer)\b`)
	reTinyOrBadgeImg    = newLazyRegexp(`(?i)\b(?:avatar|gravatar|author[-_]?photo|author[-_]?image|1x1|pixel|spacer|badge)\b`)
	reQueryDim          = newLazyRegexp(`(?i)[?&](?:w|width|h|height)=(\d{1,4})\b`)
	reClutterAttr       = newLazyRegexp(`(?i)\b(?:sidebar|related|popular|trending|recommended|most-read|more-stories|toc|table-of-contents|breadcrumb|pagination|pager|tag-cloud|tags-list|categories|social|share|widget|footer-links|footer-nav|footer-menu|nav-links|navbar|mega-menu|site-nav|site-footer)\b`)
	reSphinxPre         = newLazyRegexp(`(?is)<div\b([^>]{1,350})>\s*<div\b([^>]{1,350})>\s*<pre\b`)
	reSphinxOuterLang   = newLazyRegexp(`(?i)\bhighlight-([a-zA-Z0-9_+#-]+)\b`)
	reVitePressPre      = newLazyRegexp(`(?is)<div\b([^>]{1,500})>(\s*(?:<button\b[^>]{0,240}>[^<]{0,40}</button>\s*)?(?:<span\b[^>]{0,240}>[^<]{0,40}</span>\s*)?)<pre\b`)
	reVitePressLang     = newLazyRegexp(`(?i)\b(?:language|lang|highlight-source)-([a-zA-Z0-9_+#-]+)\b`)
	reShortBtn          = newLazyRegexp(`(?is)<button\b[^>]*>[^<]*</button>`)
	reShortLangSpan     = newLazyRegexp(`(?is)<span\b[^>]*\blang\b[^>]*>[^<]*</span>`)
	reSupFootnoteRef    = newLazyRegexp(`(?is)<sup\b([^>]{1,300})>\s*<a\b([^>]{1,300})>[\s\S]{0,60}?</a>\s*</sup>`)
	reFootnoteBackref   = newLazyRegexp(`(?is)<a\b[^>]*(?:footnote-backref|#fnref|#user-content-fnref)[^>]*>[\s\S]*?</a>`)
	reCalloutTitleElem  = newLazyRegexp(`(?is)<(p|div)\b[^>]{0,600}\b(?:markdown-alert-title|admonition-title|callout-title|starlight-aside__title|custom-block-title)\b[^>]{0,600}>([\s\S]{0,600}?)</(?:p|div)>`)
	reCalloutClassType  = newLazyRegexp(`(?i)\b(?:markdown-alert-([a-z]+)|theme-admonition-([a-z]+)|starlight-aside--([a-z]+)|(note|tip|info|warning|caution|danger|important))\b`)
	reSummarySeeAll     = newLazyRegexp(`(?i)\s+(?:see all(?:\s+hide)?|show more(?:\s+show less)?)$`)
	reDtStarSpace       = newLazyRegexp(`\*([^*\n]+)\*([A-Za-z0-9_` + "`" + `])`)
	reDtStarPlain       = newLazyRegexp(`\*([^*\n]+)\*`)
	reBlockInsideInline = newLazyRegexp(`(?i)<(?:li|ul|ol|table|blockquote|pre)\b`)
	reListBlockContent  = newLazyRegexp("(?m)```|~~~|@@(?:EFFENCE|EFCODE)_\\d+@@|^\\s*(?:#{1,6}\\s|\\|\\s|>\\s)")
	reSentinelHnCode    = newLazyRegexp(`@@HNCODE_(\d+)@@`)
	reTaskLineNorm      = newLazyRegexp(`^(\s*-\s+)\[\s*([xX])\s*\]`)
	reListIndentLine    = newLazyRegexp(`^( {2}| {4}| {6})(-\s+\S[\s\S]*)$`)
	reTrailPilcrowLink  = newLazyRegexp(`[ \t]*\[¶\]\([^)]*\)[ \t]*$`)
	reTrailPilcrowRaw   = newLazyRegexp(`[ \t]+¶$`)
	reBoilerplateLine   = newLazyRegexp(`(?i)^(?:was this (?:page )?helpful\??|yes\s*no|copy page(?:\s*copy page)*|back to top(?:\s*was this page helpful\??\s*yes\s*no)?|what could we improve on this page\?\s*submit feedback\s*skip|thanks for your feedback!?|edit this page.*|##\s+repository navigation|click to (?:show|hide) internal directories\.)$`)
	reMdnLangHeader     = newLazyRegexp("(?i)(^|\\n\\n)(js|javascript|ts|typescript|jsx|tsx|html|css|scss|json|bash|sh|shell|python|py|rust|go|sql|yaml|toml|xml|http|wasm)[ \\t]*\\n+```([a-z0-9_+#-]*)[ \\t]*\\n")
	reHelpImproveMdn    = newLazyRegexp(`(?is)\n+##[ \t]+Help improve MDN\b[\s\S]{0,600}$`)
	reAnyH1Line         = newLazyRegexp(`(?m)^#[ \t]+\S`)
	reGitHubIssueURL    = newLazyRegexp(`(?i)^https?://github\.com/[^/]+/[^/]+/(?:issues|pull)/\d+`)
	reGitHubDupH2       = newLazyRegexp(`(?i)(^#\s+[^\n]+\n+(?:(?:Open|Closed|Merged|Draft)\n+[\s\S]{0,400}?\n+)?)##\s+[^\n]+#\d+\s+[^\n]+\n+`)
	reArxivAbsURL       = newLazyRegexp(`(?i)^https?://(?:export\.)?arxiv\.org/abs/`)
	reArxivBreadcrumb   = newLazyRegexp(`^#\s+[^\n]+>\s+[^\n]+\n+`)
	reArxivTitlePrefix  = newLazyRegexp(`(?m)^#\s+Title:\s+`)
	reArxivFooter       = newLazyRegexp(`(?is)\n###\s+(?:Current browse context|Bibliographic and Citation Tools|Code, Data and Media Associated with this Article|Demos|Recommenders and Search Tools|arXivLabs:)\b[\s\S]*$`)
	reRedactedLinkGuard = newLazyRegexp(`(\[REDACTED_(?:EMAIL|SSN|PHONE|CARD)\][ \t]*)([([:])`)
	rePDFBoilerplate    = newLazyRegexp(`(?i)\b(?:hereby grants permission|proper attribution|all rights reserved|copyright\s+(?:©|\(c\)|\d{4})|published as a conference paper|under review as a conference paper|proceedings of the|preprint\.\s+under review|journalistic or\s+scholarly works)\b`)
	rePDFSkipTitleLine  = newLazyRegexp(`(?i)^(?:page\s+\d+|\d+|https?://|table of contents|arxiv:\s*\d)`)
	rePDFAllCapsLine    = newLazyRegexp(`^[A-Z][A-Z\s&.'-]{3,80}$`)
	reSchemaFenceOnly   = newLazyRegexp("(?i)^`{3,}json[ \\t]*\\r?\\n(?:\\{\\s*\"@context\"\\s*:\\s*\"https?://schema\\.org\"[^\\r\\n]{80,}\\r?\\n)+\\s*`{3,}$")
	reRfcPageFooter     = newLazyRegexp(`(?i)\[Page\s+\d+\]$`)
	reRfcRunningHeader  = newLazyRegexp(`(?i)\b(?:January|February|March|April|May|June|July|August|September|October|November|December)\s+\d{4}$`)
	reRfcSectionHeading = newLazyRegexp(`^(\d+(?:\.\d+){0,3})\.\s+([A-Z][^\r\n]{1,90})$`)
	reMwChromeFooter    = newLazyRegexp(`(?i)^(?:##+[ \t]+)?(?:Navigation menu|Namespaces|Views|Personal tools)\b`)
	reMwDropLine1       = newLazyRegexp(`(?i)^(?:\[[ \t]*\]|Edit links|Links bearbeiten|Modifier les liens|Editar enlaces|Modifica link|Toggle the table of contents|Move to sidebar|hide)$`)
	reMwDropJump        = newLazyRegexp(`(?i)^\[(?:Jump to content|Zum Inhalt springen|Aller au contenu)\]\(#[^)]*\)$`)
	reMwDropWikidata    = newLazyRegexp(`(?i)^\[[^\]]{1,64}\]\(https?://(?:www\.)?wikidata\.org/wiki/Special:EntityPage/[^)]*\)$`)
	reMwDropTagline     = newLazyRegexp(`(?i)^(?:From Wikipedia, the free encyclopedia|Aus Wikipedia, der freien Enzyklopädie|Un article de Wikipédia, l'encyclopédie libre\.?)$`)
	reMwDropLangCount   = newLazyRegexp(`(?i)^\d{1,4}[ \t]+(?:languages|language|Sprachen|langues|idiomas|lingue)$`)
	reMwDropChecked     = newLazyRegexp(`(?i)^(?:\*{1,2})?(?:Checked|Gesichtet|Vérifié|Revisado)(?:\*{1,2})?$`)
	reMwCiteLabel       = newLazyRegexp(`(?is)^(?:\d{1,4}|[a-z]|(?:note|nb|lower-alpha|upper-alpha)[ \t]*\d{1,3}|citation needed|clarification needed|when\?|who\?|dubious[\s\S]{0,48})$`)
	reMwEditOrCiteToken = newLazyRegexp(`(?i)^(?:edit|Bearbeiten(?:[ \t]*\|[ \t]*Quelltext bearbeiten)?|modifier(?:[ \t]*\|[ \t]*modifier le code)?|editar|citation needed|clarification needed|when\?|who\?|dubious[ \t]*[–-][ \t]*discuss)$`)
	reMwNumBracketToken = newLazyRegexp(`(?i)^(?:\d{1,4}|(?:note|nb)[ \t]*\d{1,3})$`)
	reStackExHost       = newLazyRegexp(`(?i)^(?:www\.)?(?:stackoverflow\.com|serverfault\.com|superuser\.com|askubuntu\.com|mathoverflow\.net|stackapps\.com|[a-z0-9.-]+\.stackexchange\.com)$`)
)

type scannedTag struct {
	index         int
	end           int
	tagNameLower  string
	rawTag        string
	attrs         string
	isClosing     bool
	isSelfClosing bool
	isDeclaration bool
}

type scannerDeadState struct {
	noCloseDbl         bool
	noCloseSgl         bool
	noCommentCloseFrom int
	noCdataCloseFrom   int
	nextGtPos          int // 0 = unknown, -1 = none left, >0 = index
}

func truncateUTF8Safe(s string, maxBytes int) string {
	if maxBytes <= 0 {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	floor := maxBytes - 3
	if floor < 0 {
		floor = 0
	}
	for cut > floor && (s[cut]&0xC0) == 0x80 {
		cut--
	}
	return s[:cut]
}

func internLowerTagName(raw string) string {
	n := len(raw)
	if n == 0 || n > 16 {
		return asciiLowerExtractString(raw)
	}
	var buf [16]byte
	for i := 0; i < n; i++ {
		c := raw[i]
		if c >= 'A' && c <= 'Z' {
			c += 'a' - 'A'
		}
		buf[i] = c
	}
	switch n {
	case 1:
		switch buf[0] {
		case 'a':
			return "a"
		case 'b':
			return "b"
		case 'i':
			return "i"
		case 'p':
			return "p"
		case 's':
			return "s"
		case 'u':
			return "u"
		case 'g':
			return "g"
		}
	case 2:
		switch string(buf[:2]) {
		case "br":
			return "br"
		case "dd":
			return "dd"
		case "dl":
			return "dl"
		case "dt":
			return "dt"
		case "em":
			return "em"
		case "h1":
			return "h1"
		case "h2":
			return "h2"
		case "h3":
			return "h3"
		case "h4":
			return "h4"
		case "h5":
			return "h5"
		case "h6":
			return "h6"
		case "hr":
			return "hr"
		case "li":
			return "li"
		case "ol":
			return "ol"
		case "td":
			return "td"
		case "th":
			return "th"
		case "tr":
			return "tr"
		case "ul":
			return "ul"
		}
	case 3:
		switch string(buf[:3]) {
		case "del":
			return "del"
		case "div":
			return "div"
		case "img":
			return "img"
		case "nav":
			return "nav"
		case "pre":
			return "pre"
		case "sub":
			return "sub"
		case "sup":
			return "sup"
		case "svg":
			return "svg"
		case "use":
			return "use"
		}
	case 4:
		switch string(buf[:4]) {
		case "body":
			return "body"
		case "code":
			return "code"
		case "form":
			return "form"
		case "head":
			return "head"
		case "html":
			return "html"
		case "link":
			return "link"
		case "main":
			return "main"
		case "mark":
			return "mark"
		case "menu":
			return "menu"
		case "meta":
			return "meta"
		case "path":
			return "path"
		case "rect":
			return "rect"
		case "span":
			return "span"
		case "time":
			return "time"
		}
	case 5:
		switch string(buf[:5]) {
		case "aside":
			return "aside"
		case "input":
			return "input"
		case "label":
			return "label"
		case "style":
			return "style"
		case "table":
			return "table"
		case "tbody":
			return "tbody"
		case "thead":
			return "thead"
		case "title":
			return "title"
		}
	case 6:
		switch string(buf[:6]) {
		case "button":
			return "button"
		case "canvas":
			return "canvas"
		case "circle":
			return "circle"
		case "figure":
			return "figure"
		case "footer":
			return "footer"
		case "header":
			return "header"
		case "iframe":
			return "iframe"
		case "option":
			return "option"
		case "script":
			return "script"
		case "select":
			return "select"
		case "source":
			return "source"
		case "strong":
			return "strong"
		}
	case 7:
		switch string(buf[:7]) {
		case "article":
			return "article"
		case "details":
			return "details"
		case "section":
			return "section"
		case "summary":
			return "summary"
		}
	case 8:
		switch string(buf[:8]) {
		case "noscript":
			return "noscript"
		case "template":
			return "template"
		}
	case 10:
		if string(buf[:10]) == "figcaption" {
			return "figcaption"
		}
		if string(buf[:10]) == "blockquote" {
			return "blockquote"
		}
	case 13:
		if string(buf[:13]) == "relative-time" {
			return "relative-time"
		}
	}
	return string(buf[:n])
}

func isTagNameBoundaryByte(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r' || b == '/' || b == '>'
}

func tryParseTagAt(src string, pos int, dead *scannerDeadState, allowDeclarations bool) (scannedTag, bool) {
	n := len(src)
	if pos+1 >= n || src[pos] != '<' {
		return scannedTag{}, false
	}
	p := pos + 1
	c1 := src[p]
	if c1 == '!' || c1 == '?' {
		if !allowDeclarations {
			return scannedTag{}, false
		}
		if c1 == '!' && p+2 < n && src[p+1] == '-' && src[p+2] == '-' {
			if dead.noCommentCloseFrom > 0 && pos >= dead.noCommentCloseFrom {
				return scannedTag{}, false
			}
			rel := strings.Index(src[p+3:], "-->")
			if rel < 0 {
				dead.noCommentCloseFrom = pos
				return scannedTag{}, false
			}
			end := p + 3 + rel + 3
			return scannedTag{
				index: pos, end: end, tagNameLower: "!comment",
				rawTag: src[pos:end], isDeclaration: true,
			}, true
		}
		if c1 == '!' && p+7 < n && strings.HasPrefix(src[p+1:], "[CDATA[") {
			if dead.noCdataCloseFrom > 0 && pos >= dead.noCdataCloseFrom {
				return scannedTag{}, false
			}
			rel := strings.Index(src[p+8:], "]]>")
			if rel < 0 {
				dead.noCdataCloseFrom = pos
				return scannedTag{}, false
			}
			end := p + 8 + rel + 3
			return scannedTag{
				index: pos, end: end, tagNameLower: "!cdata",
				rawTag: src[pos:end], isDeclaration: true,
			}, true
		}
		relGt := strings.IndexByte(src[p+1:], '>')
		if relGt < 0 {
			dead.nextGtPos = -1
			return scannedTag{}, false
		}
		end := p + 1 + relGt + 1
		return scannedTag{
			index: pos, end: end, tagNameLower: "!decl",
			rawTag: src[pos:end], isDeclaration: true,
		}, true
	}

	isClosing := false
	if c1 == '/' {
		isClosing = true
		p++
	}
	if p >= n || !((src[p] >= 'a' && src[p] <= 'z') || (src[p] >= 'A' && src[p] <= 'Z')) {
		return scannedTag{}, false
	}
	nameStart := p
	for p < n {
		ch := src[p]
		if (ch >= 'a' && ch <= 'z') || (ch >= 'A' && ch <= 'Z') || (ch >= '0' && ch <= '9') || ch == '-' || ch == ':' || ch == '_' {
			p++
		} else {
			break
		}
	}
	if p < n && !isTagNameBoundaryByte(src[p]) {
		return scannedTag{}, false
	}
	nameLower := internLowerTagName(src[nameStart:p])
	attrStart := p

	if isClosing {
		relGt := strings.IndexByte(src[p:], '>')
		if relGt < 0 {
			dead.nextGtPos = -1
			return scannedTag{}, false
		}
		gtIdx := p + relGt
		return scannedTag{
			index:        pos,
			end:          gtIdx + 1,
			tagNameLower: nameLower,
			rawTag:       src[pos : gtIdx+1],
			attrs:        src[attrStart:gtIdx],
			isClosing:    true,
		}, true
	}

	if p < n && src[p] == '>' {
		return scannedTag{
			index:        pos,
			end:          p + 1,
			tagNameLower: nameLower,
			rawTag:       src[pos : p+1],
			attrs:        "",
		}, true
	}

	if !dead.noCloseDbl && !dead.noCloseSgl {
		j := p
		// gtAbs: absolute position of the next '>' at or after j (-2 = not looked up yet, -1 = none left).
		// dblAbs / sglAbs: the next '"' / '\'' at or after j but before gtAbs, or exactly gtAbs meaning "none before
		// this '>'" (-2 = not looked up yet). Quote searches never look past the current '>', so a short tag costs
		// only its own length. Each position is searched again only once j has moved past it, so a tag with
		// thousands of balanced quoted values before a distant '>' (e.g. 100 KB of `<div class="x" ` with no '>'
		// until `</body>`) is scanned once, not once per quote pair (which was quadratic in the input size).
		gtAbs, dblAbs, sglAbs := -2, -2, -2
		nextQuote := func(cached, from int, b byte) int {
			if cached >= from && cached <= gtAbs {
				return cached
			}
			if rel := strings.IndexByte(src[from:gtAbs], b); rel >= 0 {
				return from + rel
			}
			return gtAbs
		}
		for j < n {
			if gtAbs != -1 && gtAbs < j {
				if rel := strings.IndexByte(src[j:], '>'); rel >= 0 {
					gtAbs = j + rel
				} else {
					gtAbs = -1
				}
			}
			if gtAbs < 0 {
				if strings.IndexByte(src[j:], '"') >= 0 {
					dead.noCloseDbl = true
				}
				if strings.IndexByte(src[j:], '\'') >= 0 {
					dead.noCloseSgl = true
				}
				dead.nextGtPos = -1
				return scannedTag{}, false
			}
			gtRel := gtAbs - j
			dblAbs = nextQuote(dblAbs, j, '"')
			sglAbs = nextQuote(sglAbs, j, '\'')
			qDbl, qSgl := -1, -1
			if dblAbs < gtAbs {
				qDbl = dblAbs - j
			}
			if sglAbs < gtAbs {
				qSgl = sglAbs - j
			}
			if qDbl < 0 && qSgl < 0 {
				endGt := j + gtRel
				attrEnd := endGt
				selfClosing := false
				if attrEnd > attrStart && src[attrEnd-1] == '/' {
					selfClosing = true
					attrEnd--
				}
				return scannedTag{
					index:         pos,
					end:           endGt + 1,
					tagNameLower:  nameLower,
					rawTag:        src[pos : endGt+1],
					attrs:         src[attrStart:attrEnd],
					isSelfClosing: selfClosing,
				}, true
			}
			var qChar byte
			var qOff int
			if qDbl >= 0 && (qSgl < 0 || qDbl < qSgl) {
				qChar = '"'
				qOff = j + qDbl
			} else {
				qChar = '\''
				qOff = j + qSgl
			}
			if !htmlquote.OpensValue(src, qOff) {
				j = qOff + 1
				continue
			}
			closeQ := strings.IndexByte(src[qOff+1:], qChar)
			if closeQ < 0 {
				if qChar == '"' {
					dead.noCloseDbl = true
				} else {
					dead.noCloseSgl = true
				}
				break
			}
			j = qOff + 1 + closeQ + 1
		}
	}

	for {
		j := p
		var quote byte
		for j < n {
			c := src[j]
			if quote != 0 {
				if qRel := strings.IndexByte(src[j:], quote); qRel >= 0 {
					j += qRel
					quote = 0
				} else {
					j = n
					break
				}
			} else {
				if c == '"' && !dead.noCloseDbl && htmlquote.OpensValue(src, j) {
					quote = '"'
				} else if c == '\'' && !dead.noCloseSgl && htmlquote.OpensValue(src, j) {
					quote = '\''
				} else if c == '>' {
					break
				}
			}
			j++
		}
		if j < n && src[j] == '>' {
			attrEnd := j
			selfClosing := false
			if attrEnd > attrStart && src[attrEnd-1] == '/' {
				selfClosing = true
				attrEnd--
			}
			return scannedTag{
				index:         pos,
				end:           j + 1,
				tagNameLower:  nameLower,
				rawTag:        src[pos : j+1],
				attrs:         src[attrStart:attrEnd],
				isSelfClosing: selfClosing,
			}, true
		}
		if quote == '"' {
			dead.noCloseDbl = true
			continue
		}
		if quote == '\'' {
			dead.noCloseSgl = true
			continue
		}
		dead.nextGtPos = -1
		return scannedTag{}, false
	}
}

func scanHTMLTagsLinear(rawHTML string, onTag func(scannedTag) bool, maxChars int, allowDeclarations bool) {
	scanHTMLTagsLinearOpts(rawHTML, nil, onTag, maxChars, allowDeclarations, false)
}

func scanHTMLTagsSkippingRawTextLinear(rawHTML string, onTag func(scannedTag) bool, maxChars int, allowDeclarations bool) {
	scanHTMLTagsLinearOpts(rawHTML, nil, onTag, maxChars, allowDeclarations, true)
}

func buildTagFirstByteMask(chars string) [256]bool {
	var m [256]bool
	for i := 0; i < len(chars); i++ {
		c := chars[i]
		m[c] = true
		if c >= 'a' && c <= 'z' {
			m[c-('a'-'A')] = true
		} else if c >= 'A' && c <= 'Z' {
			m[c+('a'-'A')] = true
		}
	}
	return m
}

func scanHTMLTagsFilteredSkippingRawText(rawHTML string, acceptMask *[256]bool, onTag func(scannedTag) bool, maxChars int, allowDeclarations bool) {
	scanHTMLTagsLinearOpts(rawHTML, acceptMask, onTag, maxChars, allowDeclarations, true)
}

func scanHTMLTagsLinearOpts(rawHTML string, acceptMask *[256]bool, onTag func(scannedTag) bool, maxChars int, allowDeclarations bool, skipRawText bool) {
	if maxChars <= 0 {
		maxChars = maxHTMLScanChars
	}
	src := truncateUTF8Safe(rawHTML, maxChars)
	lastGt := strings.LastIndexByte(src, '>')
	if lastGt < 0 {
		return
	}
	var dead scannerDeadState
	rawTextUnclosed := false
	rel := strings.IndexByte(src, '<')
	if rel < 0 || rel >= lastGt {
		return
	}
	pos := rel
	for pos >= 0 && pos < lastGt {
		if dead.nextGtPos == -1 {
			break
		}
		if acceptMask != nil && pos+1 < lastGt {
			b1 := src[pos+1]
			if b1 == '/' {
				if pos+2 < lastGt {
					b2 := src[pos+2]
					if isASCIIAlphaByteSlice(b2) && !acceptMask[b2] {
						if endGt, _, okEnd := skipHTMLTagEndQuoteAware(src, pos+2, &dead); okEnd {
							searchStart := endGt + 1
							if searchStart >= len(src) {
								break
							}
							nextRel := strings.IndexByte(src[searchStart:], '<')
							if nextRel < 0 {
								break
							}
							pos = searchStart + nextRel
							continue
						}
					}
				}
			} else if isASCIIAlphaByteSlice(b1) && !acceptMask[b1] && !(skipRawText && (b1 == 's' || b1 == 'S')) {
				if endGt, _, okEnd := skipHTMLTagEndQuoteAware(src, pos+1, &dead); okEnd {
					searchStart := endGt + 1
					if searchStart >= len(src) {
						break
					}
					nextRel := strings.IndexByte(src[searchStart:], '<')
					if nextRel < 0 {
						break
					}
					pos = searchStart + nextRel
					continue
				}
			}
		}
		parsed, ok := tryParseTagAt(src, pos, &dead, allowDeclarations)
		if !ok {
			if dead.nextGtPos == -1 {
				break
			}
			for pos+1 < lastGt && src[pos+1] == '<' {
				pos++
			}
			nextRel := strings.IndexByte(src[pos+1:], '<')
			if nextRel < 0 {
				break
			}
			pos = pos + 1 + nextRel
			continue
		}
		if !onTag(parsed) {
			break
		}
		searchStart := parsed.end
		if !parsed.isClosing && !parsed.isSelfClosing && !rawTextUnclosed &&
			(parsed.tagNameLower == "script" || parsed.tagNameLower == "style") && searchStart < len(src) {
			closeTag := "</script"
			if parsed.tagNameLower == "style" {
				closeTag = "</style"
			}
			closePos := findNextValidCloseTagFold(src, closeTag, searchStart)
			if !skipRawText {
				// Script and style text holds no tags: in `for(;o<n.length;)` the "<n" would otherwise run on to the
				// `>` of `</script>` and hide it. One failed search is enough, or many unclosed tags cost O(n^2).
				if closePos >= searchStart {
					searchStart = closePos
				} else {
					rawTextUnclosed = true
				}
			} else if closePos >= searchStart {
				if gtRel := strings.IndexByte(src[closePos+len(closeTag):], '>'); gtRel >= 0 {
					searchStart = closePos + len(closeTag) + gtRel + 1
				} else {
					searchStart = closePos + len(closeTag)
				}
			} else {
				break
			}
		}
		if searchStart >= len(src) {
			break
		}
		nextRel := strings.IndexByte(src[searchStart:], '<')
		if nextRel < 0 {
			break
		}
		pos = searchStart + nextRel
	}
}

func guardSplitTagReassemblyOnChunks(chunks []string, nextSuffix string, deferSet map[string]bool) []string {
	if nextSuffix == "" || len(chunks) == 0 {
		return chunks
	}
	idx := len(chunks) - 1
	for idx >= 0 && len(chunks[idx]) == 0 {
		idx--
	}
	if idx < 0 {
		return chunks
	}
	tail := chunks[idx]
	minScan := len(tail) - 64
	if minScan < 0 {
		minScan = 0
	}
	ltPos := -1
	for i := len(tail) - 1; i >= minScan; i-- {
		ch := tail[i]
		if ch == '>' || ch == '"' || ch == '\'' || ch == '=' || isASCIIWhitespaceByte(ch) || ch == '\v' || ch == '\f' {
			return chunks
		}
		if ch == '<' {
			ltPos = i
			break
		}
	}
	if ltPos < 0 {
		return chunks
	}
	if len(deferSet) > 0 {
		sufLim := len(nextSuffix)
		if sufLim > 24 {
			sufLim = 24
		}
		combined := asciiLowerExtractString(strings.ReplaceAll(tail[ltPos+1:]+nextSuffix[:sufLim], "\x00", ""))
		checkStart := 0
		if strings.HasPrefix(combined, "/") {
			checkStart = 1
		}
		for target := range deferSet {
			if len(combined) > checkStart+len(target) && strings.HasPrefix(combined[checkStart:], target) {
				if isTagNameBoundaryByte(combined[checkStart+len(target)]) {
					return chunks
				}
			}
		}
	}
	chunks[idx] = tail[:ltPos] + "&lt;" + tail[ltPos+1:]
	return chunks
}

func replaceHTMLTagsQuoteAwareLinear(rawHTML string, replacer func(scannedTag) string, maxChars int, allowDeclarations bool) string {
	if maxChars <= 0 {
		maxChars = maxHTMLScanChars
	}
	src := truncateUTF8Safe(rawHTML, maxChars)
	if strings.IndexByte(src, '<') < 0 {
		return src
	}
	var out []string
	cursor := 0
	scanHTMLTagsLinear(src, func(tag scannedTag) bool {
		if tag.index > cursor {
			out = append(out, src[cursor:tag.index])
		}
		rep := replacer(tag)
		if rep == "" && tag.end < len(src) {
			endSuf := tag.end + 24
			if endSuf > len(src) {
				endSuf = len(src)
			}
			out = guardSplitTagReassemblyOnChunks(out, src[tag.end:endSuf], nil)
		} else if rep != "" {
			out = append(out, rep)
		}
		cursor = tag.end
		return true
	}, maxChars, allowDeclarations)
	if cursor == 0 {
		return src
	}
	if cursor < len(src) {
		out = append(out, src[cursor:])
	}
	return strings.Join(out, "")
}

func stripHTMLTagsQuoteAwareLinear(rawHTML, replacement string, maxChars int) string {
	return replaceHTMLTagsQuoteAwareLinear(rawHTML, func(scannedTag) string {
		return replacement
	}, maxChars, true)
}

func hasAnyOpenTagFoldASCII(src string, tagNamesLower []string) bool {
	if len(tagNamesLower) == 0 {
		return false
	}
	if len(tagNamesLower) == 1 {
		return indexFoldASCIIExtract(src, "<"+tagNamesLower[0]) >= 0
	}
	var firstMask [256]bool
	for _, t := range tagNamesLower {
		if len(t) > 0 {
			c := t[0]
			firstMask[c] = true
			if c >= 'a' && c <= 'z' {
				firstMask[c-('a'-'A')] = true
			}
		}
	}
	n := len(src)
	pos := 0
	for pos < n {
		rel := strings.IndexByte(src[pos:], '<')
		if rel < 0 {
			return false
		}
		p := pos + rel + 1
		if p < n && firstMask[src[p]] {
			rem := src[p:]
			for _, t := range tagNamesLower {
				if hasASCIIPrefixFoldExtract(rem, t) {
					return true
				}
			}
		}
		pos = p
	}
	return false
}

func replaceHTMLOpenTagsLinear(rawHTML string, tagNamesLower []string, replacer func(scannedTag) string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = maxHTMLScanChars
	}
	src := truncateUTF8Safe(rawHTML, maxChars)
	if strings.IndexByte(src, '<') < 0 {
		return src
	}
	lastGt := strings.LastIndexByte(src, '>')
	if lastGt < 0 {
		return src
	}
	scanSrc := src
	tail := ""
	if len(src)-(lastGt+1) > 256 {
		scanSrc = src[:lastGt+1]
		tail = src[lastGt+1:]
	}
	if !hasAnyOpenTagFoldASCII(scanSrc, tagNamesLower) {
		return src
	}
	targetSet := make(map[string]bool, len(tagNamesLower))
	for _, t := range tagNamesLower {
		targetSet[t] = true
	}
	var out []string
	cursor := 0
	scanHTMLTagsLinear(scanSrc, func(tag scannedTag) bool {
		if tag.isClosing || tag.isDeclaration || !targetSet[tag.tagNameLower] {
			return true
		}
		if tag.index > cursor {
			out = append(out, scanSrc[cursor:tag.index])
		}
		rep := replacer(tag)
		if rep == "" && tag.end < len(scanSrc) {
			endSuf := tag.end + 24
			if endSuf > len(scanSrc) {
				endSuf = len(scanSrc)
			}
			out = guardSplitTagReassemblyOnChunks(out, scanSrc[tag.end:endSuf], nil)
		} else if rep != "" {
			out = append(out, rep)
		}
		cursor = tag.end
		return true
	}, maxChars, false)
	if cursor == 0 {
		return src
	}
	if cursor < len(scanSrc) {
		out = append(out, scanSrc[cursor:])
	}
	if tail != "" {
		out = append(out, tail)
	}
	return strings.Join(out, "")
}

func hasAnyExactOpenTagFoldASCII(src string, tagNamesLower []string) bool {
	if len(tagNamesLower) == 0 || len(src) < 3 {
		return false
	}
	if len(tagNamesLower) == 1 {
		t := tagNamesLower[0]
		if t == "" {
			return false
		}
		c0 := t[0]
		C0 := c0
		if c0 >= 'a' && c0 <= 'z' {
			C0 = c0 - ('a' - 'A')
		}
		tLen := len(t)
		pos := 0
		for pos < len(src) {
			rel := strings.IndexByte(src[pos:], '<')
			if rel < 0 {
				return false
			}
			lt := pos + rel
			endIdx := lt + 1 + tLen
			if endIdx >= len(src) {
				return false
			}
			c1 := src[lt+1]
			if (c1 == c0 || c1 == C0) && isTagNameBoundaryByte(src[endIdx]) {
				match := true
				for j := 1; j < tLen; j++ {
					if asciiLowerExtractByte(src[lt+1+j]) != t[j] {
						match = false
						break
					}
				}
				if match {
					return true
				}
			}
			pos = lt + 1
		}
		return false
	}
	var firstMask [256]bool
	for _, t := range tagNamesLower {
		if t == "" {
			continue
		}
		c := t[0]
		firstMask[c] = true
		if c >= 'a' && c <= 'z' {
			firstMask[c-('a'-'A')] = true
		}
	}
	pos := 0
	for pos < len(src) {
		rel := strings.IndexByte(src[pos:], '<')
		if rel < 0 {
			return false
		}
		lt := pos + rel
		if lt+2 >= len(src) {
			return false
		}
		c1 := src[lt+1]
		if firstMask[c1] {
			for _, t := range tagNamesLower {
				endIdx := lt + 1 + len(t)
				if endIdx >= len(src) || !isTagNameBoundaryByte(src[endIdx]) {
					continue
				}
				match := true
				for j := 0; j < len(t); j++ {
					if asciiLowerExtractByte(src[lt+1+j]) != t[j] {
						match = false
						break
					}
				}
				if match {
					return true
				}
			}
		}
		pos = lt + 1
	}
	return false
}

func skipHTMLTagEndQuoteAware(src string, startIdx int, dead *scannerDeadState) (int, bool, bool) {
	j := startIdx
	n := len(src)
	for j < n {
		if dead.noCloseDbl && dead.noCloseSgl {
			gtRel := strings.IndexByte(src[j:], '>')
			if gtRel < 0 {
				dead.nextGtPos = -1
				return 0, false, false
			}
			endGt := j + gtRel
			return endGt, endGt > startIdx && src[endGt-1] == '/', true
		}
		var qChar byte
		qOff := -1
		k := j
		for k < n {
			b := src[k]
			if b == '>' {
				return k, k > startIdx && src[k-1] == '/', true
			}
			if b == '"' && !dead.noCloseDbl && htmlquote.OpensValue(src, k) {
				qChar = '"'
				qOff = k
				break
			}
			if b == '\'' && !dead.noCloseSgl && htmlquote.OpensValue(src, k) {
				qChar = '\''
				qOff = k
				break
			}
			k++
		}
		if qOff < 0 {
			dead.nextGtPos = -1
			return 0, false, false
		}
		closeQ := strings.IndexByte(src[qOff+1:], qChar)
		if closeQ < 0 {
			if qChar == '"' {
				dead.noCloseDbl = true
			} else {
				dead.noCloseSgl = true
			}
			j = qOff + 1
			continue
		}
		j = qOff + 1 + closeQ + 1
	}
	dead.nextGtPos = -1
	return 0, false, false
}

func closeTagPrefixLower(tag string) string {
	switch tag {
	case "a":
		return "</a"
	case "b":
		return "</b"
	case "i":
		return "</i"
	case "s":
		return "</s"
	case "p":
		return "</p"
	case "em":
		return "</em"
	case "strong":
		return "</strong"
	case "code":
		return "</code"
	case "kbd":
		return "</kbd"
	case "td":
		return "</td"
	case "th":
		return "</th"
	case "tr":
		return "</tr"
	case "table":
		return "</table"
	case "div":
		return "</div"
	case "span":
		return "</span"
	case "li":
		return "</li"
	case "h1":
		return "</h1"
	case "h2":
		return "</h2"
	case "h3":
		return "</h3"
	case "h4":
		return "</h4"
	case "h5":
		return "</h5"
	case "h6":
		return "</h6"
	case "pre":
		return "</pre"
	case "blockquote":
		return "</blockquote"
	default:
		return "</" + tag
	}
}

func matchActiveTagIndexFoldASCII(name string, tagNamesLower []string) int {
	for i, t := range tagNamesLower {
		if len(name) != len(t) {
			continue
		}
		match := true
		for j := 0; j < len(t); j++ {
			if asciiLowerExtractByte(name[j]) != t[j] {
				match = false
				break
			}
		}
		if match {
			return i
		}
	}
	return -1
}

func replaceHTMLTagBlocksLinear(rawHTML, tagLower string, replacer func(full, attrs, inner string) string, maxChars int) string {
	return replacePairedHTMLElementsLinear(rawHTML, []string{tagLower}, func(full, _, attrs, inner string) string {
		return replacer(full, attrs, inner)
	}, maxChars, maxChars)
}

func stripHTMLTagsLinear(rawHTML string, tagNamesLower []string, replacement string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = maxHTMLScanChars
	}
	src := truncateUTF8Safe(rawHTML, maxChars)
	if strings.IndexByte(src, '<') < 0 {
		return src
	}
	lastGt := strings.LastIndexByte(src, '>')
	if lastGt < 0 {
		return src
	}
	scanSrc := src
	tail := ""
	if len(src)-(lastGt+1) > 256 {
		scanSrc = src[:lastGt+1]
		tail = src[lastGt+1:]
	}
	if !hasAnyOpenTagFoldASCII(scanSrc, tagNamesLower) {
		return src
	}
	targetSet := make(map[string]bool, len(tagNamesLower))
	var targetMask [256]bool
	for _, t := range tagNamesLower {
		targetSet[t] = true
		if len(t) > 0 {
			c := t[0]
			targetMask[c] = true
			if c >= 'a' && c <= 'z' {
				targetMask[c-('a'-'A')] = true
			}
		}
	}
	var lower string

	// Balanced O(N) stripping so nested `<nav><nav>...</nav></nav>` or `<aside>...<aside>...</aside>...</aside>` strips outer cleanly.
	var out []string
	changed := false
	lastKeepIdx := 0
	skipTag := ""
	skipDepth := 0
	skipStartIdx := 0

	scanHTMLTagsLinearOpts(scanSrc, &targetMask, func(tag scannedTag) bool {
		tName := tag.tagNameLower
		isSelf := !tag.isClosing && (fullDocVoidHTMLTags[tName] || tag.isSelfClosing)
		if skipDepth > 0 {
			if tName == skipTag {
				if tag.isClosing {
					skipDepth--
					if skipDepth == 0 {
						if replacement == "" && tag.end < len(scanSrc) {
							endSuf := tag.end + 24
							if endSuf > len(scanSrc) {
								endSuf = len(scanSrc)
							}
							out = guardSplitTagReassemblyOnChunks(out, scanSrc[tag.end:endSuf], targetSet)
						} else if replacement != "" {
							out = append(out, replacement)
						}
						lastKeepIdx = tag.end
					}
				} else if !isSelf {
					skipDepth++
				}
			}
			return true
		}
		if targetSet[tName] {
			changed = true
			if tag.isClosing {
				if tag.index > lastKeepIdx {
					out = append(out, scanSrc[lastKeepIdx:tag.index])
				}
				if replacement == "" && tag.end < len(scanSrc) {
					endSuf := tag.end + 24
					if endSuf > len(scanSrc) {
						endSuf = len(scanSrc)
					}
					out = guardSplitTagReassemblyOnChunks(out, scanSrc[tag.end:endSuf], targetSet)
				} else if replacement != "" {
					out = append(out, replacement)
				}
				lastKeepIdx = tag.end
				return true
			}
			if tag.index > lastKeepIdx {
				out = append(out, scanSrc[lastKeepIdx:tag.index])
			}
			if isSelf {
				if replacement != "" {
					out = append(out, replacement)
				}
				lastKeepIdx = tag.end
			} else {
				skipTag = tName
				skipDepth = 1
				skipStartIdx = tag.index
				if tName == "script" || tName == "style" || tName == "head" || tName == "noscript" || tName == "template" || tName == "svg" || tName == "iframe" {
					if lower == "" {
						lower = asciiLowerExtractString(scanSrc)
					}
					if findNextValidCloseTag(lower, scanSrc, "</"+tName, tag.end) < 0 {
						return false
					}
				}
			}
		}
		return true
	}, maxChars, false, false)

	if !changed && skipDepth == 0 {
		return src
	}
	if skipDepth > 0 {
		if skipTag == "script" || skipTag == "style" || skipTag == "head" || skipTag == "noscript" || skipTag == "template" || skipTag == "svg" || skipTag == "iframe" {
			// Drop unclosed raw-text/dangerous blocks cleanly.
		} else {
			out = append(out, scanSrc[skipStartIdx:])
			if tail != "" {
				out = append(out, tail)
			}
		}
	} else {
		if lastKeepIdx < len(scanSrc) {
			out = append(out, scanSrc[lastKeepIdx:])
		}
		if tail != "" {
			out = append(out, tail)
		}
	}
	return strings.Join(out, "")
}

func stripHTMLCommentsLinear(rawHTML string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = maxHTMLScanChars
	}
	src := truncateUTF8Safe(rawHTML, maxChars)
	if !strings.Contains(src, "<!--") {
		return src
	}
	return stripHtmlCommentsLinear(src, false)
}

func unescapeURLAttrAmpOnly(raw string) string {
	if strings.IndexByte(raw, '&') < 0 {
		return raw
	}
	return reURLAmpOnly.ReplaceAllString(raw, "&")
}

func parseTagAttrs(tag string) map[string]string {
	if len(tag) > 65536 {
		tag = tag[:65536]
	}
	rawAttrs := parseHTMLTagAttrs(tag)
	for k, v := range rawAttrs {
		if urlOnlyTagAttrs[k] {
			rawAttrs[k] = unescapeURLAttrAmpOnly(v)
		} else {
			rawAttrs[k] = DecodeHTMLEntities(v)
		}
	}
	return rawAttrs
}

// faviconRelRankFullDocGo ranks `<link rel>` icon candidates: an explicit `icon` token (`icon`,
// `shortcut icon`) beats `apple-touch-icon` / `mask-icon` style variants. Lower is better.
func faviconRelRank(relLower string) int {
	for _, tok := range strings.Fields(relLower) {
		if tok == "icon" {
			return 0
		}
	}
	return 1
}

// resolveFaviconHrefFullDocGo resolves an icon `href` to an absolute http(s) URL. Protocol-relative
// hrefs (`//cdn.example.com/favicon.ico`) resolve to https. Candidates that resolve to the bare
// origin root (path "/" or empty, no query) are rejected: sites commonly emit placeholder
// `apple-touch-icon href="/"` links that point at the HTML home page, not an image.
func resolveFaviconHref(rawHref, baseURL string) string {
	trimmed := strings.TrimSpace(rawHref)
	if trimmed == "" {
		return ""
	}
	var res string
	if strings.HasPrefix(trimmed, "//") && len(trimmed) > 2 && trimmed[2] != '/' && trimmed[2] != '\\' {
		res = resolveHTTPSHref("https:"+trimmed, baseURL, false)
	} else {
		res = resolveHTTPSHref(trimmed, baseURL, false)
	}
	if res == "" {
		return ""
	}
	u, err := url.Parse(res)
	if err != nil || u.Host == "" || ((u.Path == "" || u.Path == "/") && u.RawQuery == "") {
		return ""
	}
	return res
}

func resolveHTTPSHref(rawHref, baseURL string, preserveHash bool) string {
	res := resolveInlineHTMLHref(rawHref, baseURL, preserveHash)
	if res == "" {
		return ""
	}
	if u, err := url.Parse(res); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Path == "" && u.RawQuery == "" && u.Fragment == "" {
		u.Path = "/"
		return encodeUnsafeHrefChars(u.String())
	}
	return res
}

func resolveSafeMarkdownHrefOrRelative(rawHref, baseURL string, preserveHash bool) string {
	if abs := resolveHTTPSHref(rawHref, baseURL, preserveHash); abs != "" {
		return abs
	}
	if baseURL != "" || rawHref == "" {
		return ""
	}
	trimmedRaw := strings.TrimSpace(rawHref)
	if trimmedRaw == "" {
		return ""
	}
	decoded := strings.TrimSpace(stripInvisibleSmugglingChars(decodeMarkdownEntities(collapseAmpEntityChains(trimmedRaw))))
	if decoded == "" ||
		strings.HasPrefix(decoded, "#") ||
		strings.HasPrefix(decoded, "//") ||
		strings.HasPrefix(decoded, `/\`) ||
		strings.ContainsAny(decoded, " \t\r\n<>()`\"'") ||
		isDisallowedMarkdownLinkDestination(trimmedRaw) ||
		isDisallowedMarkdownLinkDestination(decoded) {
		return ""
	}
	colonIdx := strings.IndexByte(decoded, ':')
	slashIdx := strings.IndexByte(decoded, '/')
	if colonIdx > 0 && (slashIdx < 0 || colonIdx < slashIdx) {
		return ""
	}
	return encodeUnsafeHrefChars(decoded)
}
