package extract

import (
	"encoding/json"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/bartrumb/edgefetch/v2/internal/htmlquote"
)

// MaxHTMLBytes is how much of an HTML or XML page is read. The rest is ignored, so that a huge page costs a bounded time.
const MaxHTMLBytes = 2 * 1024 * 1024

const maxHTMLScanCharsFullDocGo = MaxHTMLBytes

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
	urlOnlyTagAttrsFullDocGo = map[string]bool{
		"href": true, "src": true, "srcset": true,
		"data-src": true, "data-srcset": true, "data-lazy-src": true, "data-lazy-srcset": true,
		"data-original": true, "action": true, "poster": true,
	}

	codeLangAliasesFullDocGo = map[string]string{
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

	voidHTMLTagsFullDocGo = map[string]bool{
		"area": true, "base": true, "br": true, "col": true, "embed": true,
		"hr": true, "img": true, "input": true, "link": true, "meta": true,
		"param": true, "source": true, "track": true, "wbr": true,
	}

	alwaysHiddenOrChromeClassesFullDocGo = map[string]bool{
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

	nonContentRolesFullDocGo = map[string]bool{
		"navigation": true, "search": true, "banner": true, "contentinfo": true,
		"dialog": true, "alertdialog": true, "menu": true, "menubar": true, "toolbar": true,
	}

	pdfCompoundPrefixesFullDocGo = map[string]bool{
		"self": true, "multi": true, "cross": true, "non": true, "well": true,
		"high": true, "low": true, "long": true, "short": true, "full": true,
		"part": true, "real": true, "end": true, "one": true, "two": true,
		"three": true, "four": true, "five": true, "six": true, "ten": true,
		"all": true, "auto": true, "co": true, "over": true, "under": true,
		"hyper": true, "micro": true, "macro": true, "zero": true, "open": true,
		"closed": true, "right": true, "hand": true, "rule": true, "role": true,
		"user": true, "site": true, "host": true, "edge": true, "cloud": true,
	}

	blockCloseTagsFullDocGo = map[string]bool{
		"p": true, "div": true, "section": true, "article": true, "main": true,
		"ul": true, "ol": true, "dl": true, "dd": true, "dt": true,
		"figure": true, "figcaption": true, "tr": true, "header": true, "details": true,
	}

	spaceCloseTagsFullDocGo = map[string]bool{
		"span": true, "button": true, "label": true, "time": true, "td": true, "th": true,
	}

	reURLAmpOnlyFullDocGo        = newLazyRegexp(`(?i)&(?:amp|#0*38|#x0*26);`)
	reBracketCiteNumFullDocGo    = newLazyRegexp(`\[\s+(\d{1,4})\s*\]`)
	reAuthorByPrefixFullDocGo    = newLazyRegexp(`(?i)^by\s+`)
	reAuthorURLFullDocGo         = newLazyRegexp(`(?i)\(?\s*https?://\S+\s*\)?`)
	reAuthorAndFullDocGo         = newLazyRegexp(`(?i),?\s+and\s+`)
	reAuthorTrailDashFullDocGo   = newLazyRegexp(`\s*[-–—|]\s*$`)
	reSimpleSelectorFullDocGo    = newLazyRegexp(`^([a-zA-Z][a-zA-Z0-9:-]*)?(?:#([a-zA-Z0-9_:-]+))?(?:\.([a-zA-Z0-9_:-]+))?$`)
	reLangIdentFullDocGo         = newLazyRegexp(`^[a-z0-9_+#-]{1,20}$`)
	reClassLang1FullDocGo        = newLazyRegexp(`(?i)\b(?:highlight-source-|language-|lang-|highlight-|syntax-|code-|brush:\s*)([a-zA-Z0-9_+#-]+)`)
	reClassLang2FullDocGo        = newLazyRegexp(`(?i)\b([a-zA-Z0-9_+#-]+)-(?:code|snippet)\b`)
	reClassLang3FullDocGo        = newLazyRegexp(`(?i)\bhljs\s+([a-zA-Z0-9_+#-]+)\b`)
	reClassRustFullDocGo         = newLazyRegexp(`(?i)\brust(?:-example-rendered)?\b`)
	reClassGoDocFullDocGo        = newLazyRegexp(`\bDocumentation-exampleCode\b`)
	reHeadingEditFullDocGo       = newLazyRegexp(`(?i)\s*\[\s*(?:edit|edit\s+source)(?:\s*\|\s*(?:edit|edit\s+source))?\s*\]\s*$`)
	reHeadingAddedInFullDocGo    = newLazyRegexp(`(?i)\s+¶\s+(added in\s+\S+)$`)
	reHeadingPilcrowLnkFullDocGo = newLazyRegexp(`\s*\[[§¶#]\]\([^)]*\)\s*$`)
	reHeadingTrailSymFullDocGo   = newLazyRegexp(`\s+[§¶#]+$`)
	rePlaceholderMetaFullDocGo   = newLazyRegexp(`(?i)^(?:loading(?:\.{0,3})?|untitled|please wait(?:\.{0,3})?)$`)
	rePlaceholderHashFullDocGo   = newLazyRegexp(`^#[a-zA-Z_$][\w$]*(?:\.[\w$]+)+$`)
	reResponsiveShowFullDocGo    = newLazyRegexp(`(?i)\b(?:d-(?:sm|md|lg|xl|xxl)-(?:block|flex|inline|inline-block|grid|table)|(?:sm|md|lg|xl|2xl):(?:block|flex|inline|inline-block|grid|table))\b`)
	reStyleHiddenFullDocGo       = newLazyRegexp(`(?i)(?:^|;)\s*(?:display\s*:\s*none\b|visibility\s*:\s*hidden\b|opacity\s*:\s*0(?:\.0+)?\s*(?:;|$)|font-size\s*:\s*0(?:px|em|rem|%|pt)?\s*(?:;|$))`)
	reWikiDisplayStyleFullDocGo  = newLazyRegexp(`(?s)^\{\\displaystyle\s+(.*)\}$`)
	reCommentCompanionFullDocGo  = newLazyRegexp(`(?is)<!--[\s\S]{0,600}?\bavailable as Markdown at\s+(/[A-Za-z0-9._~!$&'()*+,;=:@/%-]+\.md|https://[A-Za-z0-9._~!$&'()*+,;=:@/%-]+\.md)\b[\s\S]{0,600}?-->`)
	reYouTubeEmbedFullDocGo      = newLazyRegexp(`(?i)(?:youtube\.com|youtube-nocookie\.com)/embed/([A-Za-z0-9_-]{6,20})`)
	reTwitterDirectFullDocGo     = newLazyRegexp(`(?i)(?:twitter\.com|x\.com)/([A-Za-z0-9_]+)/status/(\d+)`)
	reTwitterWidgetFullDocGo     = newLazyRegexp(`(?i)platform\.twitter\.com/embed/Tweet\.html\?[^"']*?\bid=(\d+)`)
	reBogusCommentFullDocGo      = newLazyRegexp(`(?s)<\?[\s\S]{0,400}?\?>|<\?>`)
	reFeedbackFormFullDocGo      = newLazyRegexp(`(?i)was this (?:page )?helpful|did this help|page feedback`)
	reChromeButtonFullDocGo      = newLazyRegexp(`(?i)^(?:menu|open menu|close menu|toggle (?:menu|navigation|sidebar|theme|color mode)|on this page|table of contents|copy(?:\s+(?:for llm|as markdown|page|code|link|markdown|item path|path|url|to clipboard|head branch name to clipboard))?|copied!?|view (?:as )?markdown|open in (?:chatgpt|claude|cursor|v0|perplexity|scira)|ask ai(?:\s+about\s+this\s+page)?|yes|no|skip|submit feedback|give feedback|report an issue|back to top|dark mode|light mode|see all|hide|hide comment|show more|show less|share|format|run|search(?:\.{0,3}|\s+(?:docs|documentation))?(?:\s*(?:⌘\s*k|ctrl(?:\s*\+\s*|\s+)?k|/))?)$`)
	reLazyPlaceholderFullDocGo   = newLazyRegexp(`(?i)(?:^|[/_-])placeholder(?:[-_]{1,2}[a-z0-9_-]+)?\.(?:png|gif|svg|webp|jpe?g|avif)(?:$|[?#])`)
	reTinyOrAvatarFullDocGo      = newLazyRegexp(`(?i)\b(?:avatar|gravatar|author[-_]?photo|author[-_]?image|1x1|pixel|spacer)\b`)
	reTinyOrBadgeImgFullDocGo    = newLazyRegexp(`(?i)\b(?:avatar|gravatar|author[-_]?photo|author[-_]?image|1x1|pixel|spacer|badge)\b`)
	reQueryDimFullDocGo          = newLazyRegexp(`(?i)[?&](?:w|width|h|height)=(\d{1,4})\b`)
	reClutterAttrFullDocGo       = newLazyRegexp(`(?i)\b(?:sidebar|related|popular|trending|recommended|most-read|more-stories|toc|table-of-contents|breadcrumb|pagination|pager|tag-cloud|tags-list|categories|social|share|widget|footer-links)\b`)
	reSphinxPreFullDocGo         = newLazyRegexp(`(?is)<div\b([^>]{1,350})>\s*<div\b([^>]{1,350})>\s*<pre\b`)
	reSphinxOuterLangFullDocGo   = newLazyRegexp(`(?i)\bhighlight-([a-zA-Z0-9_+#-]+)\b`)
	reVitePressPreFullDocGo      = newLazyRegexp(`(?is)<div\b([^>]{1,500})>(\s*(?:<button\b[^>]{0,240}>[^<]{0,40}</button>\s*)?(?:<span\b[^>]{0,240}>[^<]{0,40}</span>\s*)?)<pre\b`)
	reVitePressLangFullDocGo     = newLazyRegexp(`(?i)\b(?:language|lang|highlight-source)-([a-zA-Z0-9_+#-]+)\b`)
	reShortBtnFullDocGo          = newLazyRegexp(`(?is)<button\b[^>]*>[^<]*</button>`)
	reShortLangSpanFullDocGo     = newLazyRegexp(`(?is)<span\b[^>]*\blang\b[^>]*>[^<]*</span>`)
	reSupFootnoteRefFullDocGo    = newLazyRegexp(`(?is)<sup\b([^>]{1,300})>\s*<a\b([^>]{1,300})>[\s\S]{0,60}?</a>\s*</sup>`)
	reFootnoteBackrefFullDocGo   = newLazyRegexp(`(?is)<a\b[^>]*(?:footnote-backref|#fnref|#user-content-fnref)[^>]*>[\s\S]*?</a>`)
	reCalloutTitleElemFullDocGo  = newLazyRegexp(`(?is)<(p|div)\b[^>]{0,600}\b(?:markdown-alert-title|admonition-title|callout-title|starlight-aside__title|custom-block-title)\b[^>]{0,600}>([\s\S]{0,600}?)</(?:p|div)>`)
	reCalloutClassTypeFullDocGo  = newLazyRegexp(`(?i)\b(?:markdown-alert-([a-z]+)|theme-admonition-([a-z]+)|starlight-aside--([a-z]+)|(note|tip|info|warning|caution|danger|important))\b`)
	reSummarySeeAllFullDocGo     = newLazyRegexp(`(?i)\s+(?:see all(?:\s+hide)?|show more(?:\s+show less)?)$`)
	reDtStarSpaceFullDocGo       = newLazyRegexp(`\*([^*\n]+)\*([A-Za-z0-9_` + "`" + `])`)
	reDtStarPlainFullDocGo       = newLazyRegexp(`\*([^*\n]+)\*`)
	reBlockInsideInlineFullDocGo = newLazyRegexp(`(?i)<(?:li|ul|ol|table|blockquote|pre)\b`)
	reListBlockContentFullDocGo  = newLazyRegexp("(?m)```|~~~|@@(?:EFFENCE|EFCODE)_\\d+@@|^\\s*(?:#{1,6}\\s|\\|\\s|>\\s)")
	reSentinelHnCodeFullDocGo    = newLazyRegexp(`@@HNCODE_(\d+)@@`)
	reTaskLineNormFullDocGo      = newLazyRegexp(`^(\s*-\s+)\[\s*([xX])\s*\]`)
	reListIndentLineFullDocGo    = newLazyRegexp(`^( {2}| {4}| {6})(-\s+\S[\s\S]*)$`)
	reTrailPilcrowLinkFullDocGo  = newLazyRegexp(`[ \t]*\[¶\]\([^)]*\)[ \t]*$`)
	reTrailPilcrowRawFullDocGo   = newLazyRegexp(`[ \t]+¶$`)
	reBoilerplateLineFullDocGo   = newLazyRegexp(`(?i)^(?:was this (?:page )?helpful\??|yes\s*no|copy page(?:\s*copy page)*|back to top(?:\s*was this page helpful\??\s*yes\s*no)?|what could we improve on this page\?\s*submit feedback\s*skip|thanks for your feedback!?|edit this page.*|##\s+repository navigation|click to (?:show|hide) internal directories\.)$`)
	reMdnLangHeaderFullDocGo     = newLazyRegexp("(?i)(^|\\n\\n)(js|javascript|ts|typescript|jsx|tsx|html|css|scss|json|bash|sh|shell|python|py|rust|go|sql|yaml|toml|xml|http|wasm)[ \\t]*\\n+```([a-z0-9_+#-]*)[ \\t]*\\n")
	reHelpImproveMdnFullDocGo    = newLazyRegexp(`(?is)\n+##[ \t]+Help improve MDN\b[\s\S]{0,600}$`)
	reAnyH1LineFullDocGo         = newLazyRegexp(`(?m)^#[ \t]+\S`)
	reGitHubIssueURLFullDocGo    = newLazyRegexp(`(?i)^https?://github\.com/[^/]+/[^/]+/(?:issues|pull)/\d+`)
	reGitHubDupH2FullDocGo       = newLazyRegexp(`(?i)(^#\s+[^\n]+\n+(?:(?:Open|Closed|Merged|Draft)\n+[\s\S]{0,400}?\n+)?)##\s+[^\n]+#\d+\s+[^\n]+\n+`)
	reArxivAbsURLFullDocGo       = newLazyRegexp(`(?i)^https?://(?:export\.)?arxiv\.org/abs/`)
	reArxivBreadcrumbFullDocGo   = newLazyRegexp(`^#\s+[^\n]+>\s+[^\n]+\n+`)
	reArxivTitlePrefixFullDocGo  = newLazyRegexp(`(?m)^#\s+Title:\s+`)
	reArxivFooterFullDocGo       = newLazyRegexp(`(?is)\n###\s+(?:Current browse context|Bibliographic and Citation Tools|Code, Data and Media Associated with this Article|Demos|Recommenders and Search Tools|arXivLabs:)\b[\s\S]*$`)
	reRedactedLinkGuardFullDocGo = newLazyRegexp(`(\[REDACTED_(?:EMAIL|SSN|PHONE|CARD)\][ \t]*)([([:])`)
	rePDFBoilerplateFullDocGo    = newLazyRegexp(`(?i)\b(?:hereby grants permission|proper attribution|all rights reserved|copyright\s+(?:©|\(c\)|\d{4})|published as a conference paper|under review as a conference paper|proceedings of the|preprint\.\s+under review|journalistic or\s+scholarly works)\b`)
	rePDFSkipTitleLineFullDocGo  = newLazyRegexp(`(?i)^(?:page\s+\d+|\d+|https?://|table of contents|arxiv:\s*\d)`)
	rePDFAllCapsLineFullDocGo    = newLazyRegexp(`^[A-Z][A-Z\s&.'-]{3,80}$`)
	reSchemaFenceOnlyFullDocGo   = newLazyRegexp("(?i)^`{3,}json[ \\t]*\\r?\\n(?:\\{\\s*\"@context\"\\s*:\\s*\"https?://schema\\.org\"[^\\r\\n]{80,}\\r?\\n)+\\s*`{3,}$")
	reRfcPageFooterFullDocGo     = newLazyRegexp(`(?i)\[Page\s+\d+\]$`)
	reRfcRunningHeaderFullDocGo  = newLazyRegexp(`(?i)\b(?:January|February|March|April|May|June|July|August|September|October|November|December)\s+\d{4}$`)
	reRfcSectionHeadingFullDocGo = newLazyRegexp(`^(\d+(?:\.\d+){0,3})\.\s+([A-Z][^\r\n]{1,90})$`)
	reMwChromeFooterFullDocGo    = newLazyRegexp(`(?i)^(?:##+[ \t]+)?(?:Navigation menu|Namespaces|Views|Personal tools)\b`)
	reMwDropLine1FullDocGo       = newLazyRegexp(`(?i)^(?:\[[ \t]*\]|Edit links|Links bearbeiten|Modifier les liens|Editar enlaces|Modifica link|Toggle the table of contents|Move to sidebar|hide)$`)
	reMwDropJumpFullDocGo        = newLazyRegexp(`(?i)^\[(?:Jump to content|Zum Inhalt springen|Aller au contenu)\]\(#[^)]*\)$`)
	reMwDropWikidataFullDocGo    = newLazyRegexp(`(?i)^\[[^\]]{1,64}\]\(https?://(?:www\.)?wikidata\.org/wiki/Special:EntityPage/[^)]*\)$`)
	reMwDropTaglineFullDocGo     = newLazyRegexp(`(?i)^(?:From Wikipedia, the free encyclopedia|Aus Wikipedia, der freien Enzyklopädie|Un article de Wikipédia, l'encyclopédie libre\.?)$`)
	reMwDropLangCountFullDocGo   = newLazyRegexp(`(?i)^\d{1,4}[ \t]+(?:languages|language|Sprachen|langues|idiomas|lingue)$`)
	reMwDropCheckedFullDocGo     = newLazyRegexp(`(?i)^(?:\*{1,2})?(?:Checked|Gesichtet|Vérifié|Revisado)(?:\*{1,2})?$`)
	reMwCiteLabelFullDocGo       = newLazyRegexp(`(?is)^(?:\d{1,4}|[a-z]|(?:note|nb|lower-alpha|upper-alpha)[ \t]*\d{1,3}|citation needed|clarification needed|when\?|who\?|dubious[\s\S]{0,48})$`)
	reMwEditOrCiteTokenFullDocGo = newLazyRegexp(`(?i)^(?:edit|Bearbeiten(?:[ \t]*\|[ \t]*Quelltext bearbeiten)?|modifier(?:[ \t]*\|[ \t]*modifier le code)?|editar|citation needed|clarification needed|when\?|who\?|dubious[ \t]*[–-][ \t]*discuss)$`)
	reMwNumBracketTokenFullDocGo = newLazyRegexp(`(?i)^(?:\d{1,4}|(?:note|nb)[ \t]*\d{1,3})$`)
	reStackExHostFullDocGo       = newLazyRegexp(`(?i)^(?:www\.)?(?:stackoverflow\.com|serverfault\.com|superuser\.com|askubuntu\.com|mathoverflow\.net|stackapps\.com|[a-z0-9.-]+\.stackexchange\.com)$`)
)

type scannedTagFullDocGo struct {
	index         int
	end           int
	tagNameLower  string
	rawTag        string
	attrs         string
	isClosing     bool
	isSelfClosing bool
	isDeclaration bool
}

type scannerDeadStateFullDocGo struct {
	noCloseDbl         bool
	noCloseSgl         bool
	noCommentCloseFrom int
	noCdataCloseFrom   int
	nextGtPos          int // 0 = unknown, -1 = none left, >0 = index
}

func truncateUTF8SafeFullDocGo(s string, maxBytes int) string {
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

func internLowerTagNameFullDocGo(raw string) string {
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

func isTagNameBoundaryByteFullDocGo(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\v' || b == '\f' || b == '\r' || b == '/' || b == '>'
}

func tryParseTagAtFullDocGo(src string, pos int, dead *scannerDeadStateFullDocGo, allowDeclarations bool) (scannedTagFullDocGo, bool) {
	n := len(src)
	if pos+1 >= n || src[pos] != '<' {
		return scannedTagFullDocGo{}, false
	}
	p := pos + 1
	c1 := src[p]
	if c1 == '!' || c1 == '?' {
		if !allowDeclarations {
			return scannedTagFullDocGo{}, false
		}
		if c1 == '!' && p+2 < n && src[p+1] == '-' && src[p+2] == '-' {
			if dead.noCommentCloseFrom > 0 && pos >= dead.noCommentCloseFrom {
				return scannedTagFullDocGo{}, false
			}
			rel := strings.Index(src[p+3:], "-->")
			if rel < 0 {
				dead.noCommentCloseFrom = pos
				return scannedTagFullDocGo{}, false
			}
			end := p + 3 + rel + 3
			return scannedTagFullDocGo{
				index: pos, end: end, tagNameLower: "!comment",
				rawTag: src[pos:end], isDeclaration: true,
			}, true
		}
		if c1 == '!' && p+7 < n && strings.HasPrefix(src[p+1:], "[CDATA[") {
			if dead.noCdataCloseFrom > 0 && pos >= dead.noCdataCloseFrom {
				return scannedTagFullDocGo{}, false
			}
			rel := strings.Index(src[p+8:], "]]>")
			if rel < 0 {
				dead.noCdataCloseFrom = pos
				return scannedTagFullDocGo{}, false
			}
			end := p + 8 + rel + 3
			return scannedTagFullDocGo{
				index: pos, end: end, tagNameLower: "!cdata",
				rawTag: src[pos:end], isDeclaration: true,
			}, true
		}
		relGt := strings.IndexByte(src[p+1:], '>')
		if relGt < 0 {
			dead.nextGtPos = -1
			return scannedTagFullDocGo{}, false
		}
		end := p + 1 + relGt + 1
		return scannedTagFullDocGo{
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
		return scannedTagFullDocGo{}, false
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
	if p < n && !isTagNameBoundaryByteFullDocGo(src[p]) {
		return scannedTagFullDocGo{}, false
	}
	nameLower := internLowerTagNameFullDocGo(src[nameStart:p])
	attrStart := p

	if isClosing {
		relGt := strings.IndexByte(src[p:], '>')
		if relGt < 0 {
			dead.nextGtPos = -1
			return scannedTagFullDocGo{}, false
		}
		gtIdx := p + relGt
		return scannedTagFullDocGo{
			index:        pos,
			end:          gtIdx + 1,
			tagNameLower: nameLower,
			rawTag:       src[pos : gtIdx+1],
			attrs:        src[attrStart:gtIdx],
			isClosing:    true,
		}, true
	}

	if p < n && src[p] == '>' {
		return scannedTagFullDocGo{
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
				return scannedTagFullDocGo{}, false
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
				return scannedTagFullDocGo{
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
			return scannedTagFullDocGo{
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
		return scannedTagFullDocGo{}, false
	}
}

func scanHTMLTagsLinearFullDocGo(rawHTML string, onTag func(scannedTagFullDocGo) bool, maxChars int, allowDeclarations bool) {
	scanHTMLTagsLinearFullDocGoOpts(rawHTML, nil, onTag, maxChars, allowDeclarations, false)
}

func scanHTMLTagsSkippingRawTextLinearFullDocGo(rawHTML string, onTag func(scannedTagFullDocGo) bool, maxChars int, allowDeclarations bool) {
	scanHTMLTagsLinearFullDocGoOpts(rawHTML, nil, onTag, maxChars, allowDeclarations, true)
}

func buildTagFirstByteMaskFullDocGo(chars string) [256]bool {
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

func scanHTMLTagsFilteredSkippingRawTextFullDocGo(rawHTML string, acceptMask *[256]bool, onTag func(scannedTagFullDocGo) bool, maxChars int, allowDeclarations bool) {
	scanHTMLTagsLinearFullDocGoOpts(rawHTML, acceptMask, onTag, maxChars, allowDeclarations, true)
}

func scanHTMLTagsLinearFullDocGoOpts(rawHTML string, acceptMask *[256]bool, onTag func(scannedTagFullDocGo) bool, maxChars int, allowDeclarations bool, skipRawText bool) {
	if maxChars <= 0 {
		maxChars = maxHTMLScanCharsFullDocGo
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, maxChars)
	lastGt := strings.LastIndexByte(src, '>')
	if lastGt < 0 {
		return
	}
	var dead scannerDeadStateFullDocGo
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
					if isASCIIAlphaByteSliceGo(b2) && !acceptMask[b2] {
						if endGt, _, okEnd := skipHTMLTagEndQuoteAwareFullDocGo(src, pos+2, &dead); okEnd {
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
			} else if isASCIIAlphaByteSliceGo(b1) && !acceptMask[b1] && !(skipRawText && (b1 == 's' || b1 == 'S')) {
				if endGt, _, okEnd := skipHTMLTagEndQuoteAwareFullDocGo(src, pos+1, &dead); okEnd {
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
		parsed, ok := tryParseTagAtFullDocGo(src, pos, &dead, allowDeclarations)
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
			closePos := findNextValidCloseTagFoldGo(src, closeTag, searchStart)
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

func guardSplitTagReassemblyOnChunksFullDocGo(chunks []string, nextSuffix string, deferSet map[string]bool) []string {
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
				if isTagNameBoundaryByteFullDocGo(combined[checkStart+len(target)]) {
					return chunks
				}
			}
		}
	}
	chunks[idx] = tail[:ltPos] + "&lt;" + tail[ltPos+1:]
	return chunks
}

func replaceHTMLTagsQuoteAwareLinearFullDocGo(rawHTML string, replacer func(scannedTagFullDocGo) string, maxChars int, allowDeclarations bool) string {
	if maxChars <= 0 {
		maxChars = maxHTMLScanCharsFullDocGo
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, maxChars)
	if strings.IndexByte(src, '<') < 0 {
		return src
	}
	var out []string
	cursor := 0
	scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
		if tag.index > cursor {
			out = append(out, src[cursor:tag.index])
		}
		rep := replacer(tag)
		if rep == "" && tag.end < len(src) {
			endSuf := tag.end + 24
			if endSuf > len(src) {
				endSuf = len(src)
			}
			out = guardSplitTagReassemblyOnChunksFullDocGo(out, src[tag.end:endSuf], nil)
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

func stripHTMLTagsQuoteAwareLinearFullDocGo(rawHTML, replacement string, maxChars int) string {
	return replaceHTMLTagsQuoteAwareLinearFullDocGo(rawHTML, func(scannedTagFullDocGo) string {
		return replacement
	}, maxChars, true)
}

func hasAnyOpenTagFoldASCIIFullDocGo(src string, tagNamesLower []string) bool {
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
				if hasASCIIPrefixFoldExtractGo(rem, t) {
					return true
				}
			}
		}
		pos = p
	}
	return false
}

func replaceHTMLOpenTagsLinearFullDocGo(rawHTML string, tagNamesLower []string, replacer func(scannedTagFullDocGo) string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = maxHTMLScanCharsFullDocGo
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, maxChars)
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
	if !hasAnyOpenTagFoldASCIIFullDocGo(scanSrc, tagNamesLower) {
		return src
	}
	targetSet := make(map[string]bool, len(tagNamesLower))
	for _, t := range tagNamesLower {
		targetSet[t] = true
	}
	var out []string
	cursor := 0
	scanHTMLTagsLinearFullDocGo(scanSrc, func(tag scannedTagFullDocGo) bool {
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
			out = guardSplitTagReassemblyOnChunksFullDocGo(out, scanSrc[tag.end:endSuf], nil)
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

func hasAnyExactOpenTagFoldASCIIFullDocGo(src string, tagNamesLower []string) bool {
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
			if (c1 == c0 || c1 == C0) && isTagNameBoundaryByteFullDocGo(src[endIdx]) {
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
				if endIdx >= len(src) || !isTagNameBoundaryByteFullDocGo(src[endIdx]) {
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

func skipHTMLTagEndQuoteAwareFullDocGo(src string, startIdx int, dead *scannerDeadStateFullDocGo) (int, bool, bool) {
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

func closeTagPrefixLowerFullDocGo(tag string) string {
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

func matchActiveTagIndexFoldASCIIFullDocGo(name string, tagNamesLower []string) int {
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

func replaceHTMLTagBlocksLinearFullDocGo(rawHTML, tagLower string, replacer func(full, attrs, inner string) string, maxChars int) string {
	return replacePairedHTMLElementsLinearFullDocGo(rawHTML, []string{tagLower}, func(full, _, attrs, inner string) string {
		return replacer(full, attrs, inner)
	}, maxChars, maxChars)
}

func stripHTMLTagsLinearFullDocGo(rawHTML string, tagNamesLower []string, replacement string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = maxHTMLScanCharsFullDocGo
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, maxChars)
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
	if !hasAnyOpenTagFoldASCIIFullDocGo(scanSrc, tagNamesLower) {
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
	lastKeepIdx := 0
	skipTag := ""
	skipDepth := 0
	skipStartIdx := 0

	scanHTMLTagsLinearFullDocGoOpts(scanSrc, &targetMask, func(tag scannedTagFullDocGo) bool {
		tName := tag.tagNameLower
		isSelf := !tag.isClosing && (voidHTMLTagsFullDocGo[tName] || tag.isSelfClosing)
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
							out = guardSplitTagReassemblyOnChunksFullDocGo(out, scanSrc[tag.end:endSuf], targetSet)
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
			if tag.isClosing {
				out = append(out, scanSrc[lastKeepIdx:tag.index])
				if replacement == "" && tag.end < len(scanSrc) {
					endSuf := tag.end + 24
					if endSuf > len(scanSrc) {
						endSuf = len(scanSrc)
					}
					out = guardSplitTagReassemblyOnChunksFullDocGo(out, scanSrc[tag.end:endSuf], targetSet)
				} else if replacement != "" {
					out = append(out, replacement)
				}
				lastKeepIdx = tag.end
				return true
			}
			out = append(out, scanSrc[lastKeepIdx:tag.index])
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
					if findNextValidCloseTagGo(lower, scanSrc, "</"+tName, tag.end) < 0 {
						return false
					}
				}
			}
		}
		return true
	}, maxChars, false, false)

	if len(out) == 0 && skipDepth == 0 {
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

func stripHTMLCommentsLinearFullDocGo(rawHTML string, maxChars int) string {
	if maxChars <= 0 {
		maxChars = maxHTMLScanCharsFullDocGo
	}
	src := truncateUTF8SafeFullDocGo(rawHTML, maxChars)
	if !strings.Contains(src, "<!--") {
		return src
	}
	return stripHtmlCommentsLinearGo(src, false)
}

func unescapeURLAttrAmpOnlyFullDocGo(raw string) string {
	if strings.IndexByte(raw, '&') < 0 {
		return raw
	}
	return reURLAmpOnlyFullDocGo.ReplaceAllString(raw, "&")
}

func parseTagAttrsFullDocGo(tag string) map[string]string {
	if len(tag) > 65536 {
		tag = tag[:65536]
	}
	rawAttrs := parseHTMLTagAttrsGo(tag)
	for k, v := range rawAttrs {
		if urlOnlyTagAttrsFullDocGo[k] {
			rawAttrs[k] = unescapeURLAttrAmpOnlyFullDocGo(v)
		} else {
			rawAttrs[k] = DecodeHTMLEntities(v)
		}
	}
	return rawAttrs
}

// faviconRelRankFullDocGo ranks `<link rel>` icon candidates: an explicit `icon` token (`icon`,
// `shortcut icon`) beats `apple-touch-icon` / `mask-icon` style variants. Lower is better.
func faviconRelRankFullDocGo(relLower string) int {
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
func resolveFaviconHrefFullDocGo(rawHref, baseURL string) string {
	trimmed := strings.TrimSpace(rawHref)
	if trimmed == "" {
		return ""
	}
	var res string
	if strings.HasPrefix(trimmed, "//") && len(trimmed) > 2 && trimmed[2] != '/' && trimmed[2] != '\\' {
		res = resolveHTTPSHrefFullDocGo("https:"+trimmed, baseURL, false)
	} else {
		res = resolveHTTPSHrefFullDocGo(trimmed, baseURL, false)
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

func resolveHTTPSHrefFullDocGo(rawHref, baseURL string, preserveHash bool) string {
	res := resolveInlineHTMLHrefGo(rawHref, baseURL, preserveHash)
	if res == "" {
		return ""
	}
	if u, err := url.Parse(res); err == nil && (u.Scheme == "https" || u.Scheme == "http") && u.Path == "" && u.RawQuery == "" && u.Fragment == "" {
		u.Path = "/"
		return encodeUnsafeHrefCharsGo(u.String())
	}
	return res
}

func resolveSafeMarkdownHrefOrRelativeFullDocGo(rawHref, baseURL string, preserveHash bool) string {
	if abs := resolveHTTPSHrefFullDocGo(rawHref, baseURL, preserveHash); abs != "" {
		return abs
	}
	if baseURL != "" || rawHref == "" {
		return ""
	}
	trimmedRaw := strings.TrimSpace(rawHref)
	if trimmedRaw == "" {
		return ""
	}
	decoded := strings.TrimSpace(stripInvisibleSmugglingCharsGo(decodeMarkdownEntitiesGo(collapseAmpEntityChainsGo(trimmedRaw))))
	if decoded == "" ||
		strings.HasPrefix(decoded, "#") ||
		strings.HasPrefix(decoded, "//") ||
		strings.HasPrefix(decoded, `/\`) ||
		strings.ContainsAny(decoded, " \t\r\n<>()`\"'") ||
		isDisallowedMarkdownLinkDestinationGo(trimmedRaw) ||
		isDisallowedMarkdownLinkDestinationGo(decoded) {
		return ""
	}
	colonIdx := strings.IndexByte(decoded, ':')
	slashIdx := strings.IndexByte(decoded, '/')
	if colonIdx > 0 && (slashIdx < 0 || colonIdx < slashIdx) {
		return ""
	}
	return encodeUnsafeHrefCharsGo(decoded)
}

func isPunctClusterByteFullDocGo(b byte) bool {
	switch b {
	case ',', '.', ';', ':', '!', '?', ')', ']', '}':
		return true
	}
	return false
}

func collapseTagBoundaryPunctuationFullDocGo(s string) string {
	if s == "" || strings.IndexByte(s, ' ') < 0 {
		return s
	}
	// 1) Collapse spaces before `[,.;:!?)\]}]` when NOT preceded by `[` and when followed by whitespace, EOS, or `[,.;:!?)\]}]`.
	maybeApos := false
	{
		var sb strings.Builder
		last := 0
		pos := 0
		n := len(s)
		for pos < n {
			rel := strings.IndexByte(s[pos:], ' ')
			if rel < 0 {
				break
			}
			i := pos + rel
			j := i + 1
			for j < n && s[j] == ' ' {
				j++
			}
			if j < n && (s[j] == '\'' || s[j] == 0xe2) {
				maybeApos = true
			}
			if (i == 0 || s[i-1] != '[') && j < n && isPunctClusterByteFullDocGo(s[j]) {
				after := j + 1
				if after >= n || isASCIIWhitespaceByte(s[after]) || isPunctClusterByteFullDocGo(s[after]) {
					if sb.Cap() == 0 {
						sb.Grow(n)
					}
					sb.WriteString(s[last:i])
					sb.WriteByte(s[j])
					last = after
					pos = after
					continue
				}
			}
			pos = j
		}
		if last > 0 {
			sb.WriteString(s[last:])
			s = sb.String()
		}
	}

	// 2) Collapse spaces before apostrophe contractions (`'s`, `'t`, `'re`, `'ve`, `'ll`, `'d`, `'m` and curly `’`).
	if maybeApos {
		var sb strings.Builder
		last := 0
		i := 0
		n := len(s)
		for i < n {
			rel := strings.IndexByte(s[i:], ' ')
			if rel < 0 {
				break
			}
			spStart := i + rel
			j := spStart + 1
			for j < n && s[j] == ' ' {
				j++
			}
			aposLen := 0
			if j < n && s[j] == '\'' {
				aposLen = 1
			} else if j+3 <= n && s[j:j+3] == "\u2019" {
				aposLen = 3
			}
			if aposLen > 0 {
				tail := s[j+aposLen:]
				sufLen := matchContractionSuffixFullDocGo(tail)
				if sufLen > 0 {
					if sb.Cap() == 0 {
						sb.Grow(n)
					}
					sb.WriteString(s[last:spStart])
					sb.WriteString(s[j : j+aposLen+sufLen])
					last = j + aposLen + sufLen
					i = last
					continue
				}
			}
			i = j
		}
		if last > 0 {
			sb.WriteString(s[last:])
			s = sb.String()
		}
	}

	// 3) Collapse `( +` before non-whitespace, non-`)`
	if strings.Contains(s, "( ") {
		var sb strings.Builder
		last := 0
		pos := 0
		n := len(s)
		for pos < n {
			rel := strings.Index(s[pos:], "( ")
			if rel < 0 {
				break
			}
			i := pos + rel
			j := i + 2
			for j < n && s[j] == ' ' {
				j++
			}
			if j < n && !isASCIIWhitespaceByte(s[j]) && s[j] != ')' {
				if sb.Cap() == 0 {
					sb.Grow(n)
				}
				sb.WriteString(s[last:i])
				sb.WriteByte('(')
				last = j
				pos = j
				continue
			}
			pos = j
		}
		if last > 0 {
			sb.WriteString(s[last:])
			s = sb.String()
		}
	}

	// 4) Collapse `[\s+(\d{1,4})\s*]` -> `[$1]`
	if strings.Contains(s, "[ ") || strings.Contains(s, "[\t") || strings.Contains(s, "[\n") {
		s = reBracketCiteNumFullDocGo.ReplaceAllString(s, "[$1]")
	}
	return s
}

func matchContractionSuffixFullDocGo(tail string) int {
	if len(tail) == 0 {
		return 0
	}
	isWordEnd := func(idx int) bool {
		if idx >= len(tail) {
			return true
		}
		r, _ := utf8.DecodeRuneInString(tail[idx:])
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '_'
	}
	if len(tail) >= 2 {
		two := asciiLowerExtractString(tail[:2])
		if (two == "re" || two == "ve" || two == "ll") && isWordEnd(2) {
			return 2
		}
	}
	one := asciiLowerExtractByte(tail[0])
	if (one == 's' || one == 't' || one == 'd' || one == 'm') && isWordEnd(1) {
		return 1
	}
	return 0
}

func normalizeSpacesSinglePassFullDocGo(s string) string {
	n := len(s)
	if n == 0 {
		return ""
	}
	var sb strings.Builder
	i := 0
	for i < n {
		b := s[i]
		if b < 0x80 {
			if isASCIIWhitespaceByte(b) {
				i++
				continue
			}
			break
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if !unicode.IsSpace(r) {
			break
		}
		i += w
	}
	if i >= n {
		return ""
	}
	start := i
	lastEmit := start
	inSpace := false
	for i < n {
		b := s[i]
		if b < 0x80 {
			if b == ' ' {
				if inSpace {
					if sb.Cap() == 0 {
						sb.Grow(n - start)
					}
					sb.WriteString(s[lastEmit:i])
					for i < n && s[i] == ' ' {
						i++
					}
					lastEmit = i
					continue
				}
				inSpace = true
				i++
				continue
			}
			if b == '\t' || b == '\n' || b == '\r' || b == '\v' || b == '\f' {
				if sb.Cap() == 0 {
					sb.Grow(n - start)
				}
				sb.WriteString(s[lastEmit:i])
				if !inSpace {
					sb.WriteByte(' ')
					inSpace = true
				}
				i++
				lastEmit = i
				continue
			}
			inSpace = false
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(s[i:])
		if unicode.IsSpace(r) {
			if sb.Cap() == 0 {
				sb.Grow(n - start)
			}
			sb.WriteString(s[lastEmit:i])
			if !inSpace {
				sb.WriteByte(' ')
				inSpace = true
			}
			i += w
			lastEmit = i
			continue
		}
		inSpace = false
		i += w
	}
	if sb.Cap() == 0 {
		// Trim any trailing ASCII/Unicode whitespace already handled? Check end.
		end := n
		for end > start {
			b := s[end-1]
			if b < 0x80 {
				if isASCIIWhitespaceByte(b) {
					end--
					continue
				}
				break
			}
			r, w := utf8.DecodeLastRuneInString(s[start:end])
			if !unicode.IsSpace(r) {
				break
			}
			end -= w
		}
		return s[start:end]
	}
	sb.WriteString(s[lastEmit:])
	out := sb.String()
	for len(out) > 0 && out[len(out)-1] == ' ' {
		out = out[:len(out)-1]
	}
	return out
}

func cleanInlineHTMLFullDocGo(fragment string) string {
	if fragment == "" {
		return ""
	}
	stripped := replaceHTMLTagsQuoteAwareLinearFullDocGo(fragment, func(t scannedTagFullDocGo) string {
		if !t.isClosing && t.tagNameLower == "wbr" {
			return ""
		}
		return " "
	}, maxHTMLScanCharsFullDocGo, true)
	decoded := stripInvisibleSmugglingCharsGo(DecodeHTMLEntities(stripped))
	joined := normalizeSpacesSinglePassFullDocGo(decoded)
	return collapseTagBoundaryPunctuationFullDocGo(joined)
}

func hasASCIIPrefixFoldExtractGo(s, lowerPrefix string) bool {
	if len(s) < len(lowerPrefix) {
		return false
	}
	for i := 0; i < len(lowerPrefix); i++ {
		if asciiLowerExtractByte(s[i]) != lowerPrefix[i] {
			return false
		}
	}
	return true
}

// escapeUnsafeTextOpenersGo escapes what decoding entities may have turned into a tag or a script link:
// `/<(?=[a-zA-Z!/\?]|[ \t]*(?:javascript|vbscript|data|file|blob):)/gi` -> `&lt;`,
// preserving benign math/prose such as `5 < 10`.
func escapeUnsafeTextOpenersGo(s string) string {
	if s == "" || strings.IndexByte(s, '<') < 0 {
		return s
	}
	n := len(s)
	var sb strings.Builder
	last := 0
	i := 0
	for i < n {
		rel := strings.IndexByte(s[i:], '<')
		if rel < 0 {
			break
		}
		pos := i + rel
		escape := false
		if pos+1 < n {
			nx := s[pos+1]
			if (nx >= 'a' && nx <= 'z') || (nx >= 'A' && nx <= 'Z') || nx == '!' || nx == '/' || nx == '?' {
				escape = true
			} else {
				j := pos + 1
				for j < n && (s[j] == ' ' || s[j] == '\t') {
					j++
				}
				rem := s[j:]
				if hasASCIIPrefixFoldExtractGo(rem, "javascript:") ||
					hasASCIIPrefixFoldExtractGo(rem, "vbscript:") ||
					hasASCIIPrefixFoldExtractGo(rem, "data:") ||
					hasASCIIPrefixFoldExtractGo(rem, "file:") ||
					hasASCIIPrefixFoldExtractGo(rem, "blob:") {
					escape = true
				}
			}
		}
		if escape {
			if sb.Cap() == 0 {
				sb.Grow(n + 16)
			}
			sb.WriteString(s[last:pos])
			sb.WriteString("&lt;")
			last = pos + 1
		}
		i = pos + 1
	}
	if last == 0 {
		return s
	}
	sb.WriteString(s[last:])
	return sb.String()
}

func cleanPlainHTMLTextFullDocGo(fragment string) string {
	if fragment == "" {
		return ""
	}
	cleaned := fragment
	for pass := 0; pass < 4 && strings.IndexByte(cleaned, '<') >= 0 && strings.IndexByte(cleaned, '>') >= 0; pass++ {
		next := replaceHTMLTagsQuoteAwareLinearFullDocGo(cleaned, func(t scannedTagFullDocGo) string {
			if !t.isClosing && t.tagNameLower == "wbr" {
				return ""
			}
			return " "
		}, maxHTMLScanCharsFullDocGo, true)
		if next == cleaned {
			break
		}
		cleaned = next
	}
	return cleanInlineHTMLFullDocGo(cleaned)
}

func cleanInlineHTMLMarkdownProseFullDocGo(fragment string) string {
	if fragment == "" {
		return ""
	}
	stripped := replaceHTMLTagsQuoteAwareLinearFullDocGo(fragment, func(t scannedTagFullDocGo) string {
		if !t.isClosing && t.tagNameLower == "wbr" {
			return ""
		}
		return " "
	}, maxHTMLScanCharsFullDocGo, true)
	decoded := stripInvisibleSmugglingCharsGo(decodeMarkdownProseEntitiesPreservingLinksAndLtGo(stripped))
	joined := normalizeSpacesSinglePassFullDocGo(decoded)
	return collapseTagBoundaryPunctuationFullDocGo(joined)
}

func isLazyPlaceholderImageURLFullDocGo(urlStr string) bool {
	trimmed := strings.TrimSpace(urlStr)
	if trimmed == "" || strings.HasPrefix(asciiLowerExtractString(trimmed[:minInt(len(trimmed), 6)]), "data:") {
		return true
	}
	return reLazyPlaceholderFullDocGo.MatchString(trimmed)
}

func isTinyOrAvatarImageURLFullDocGo(urlStr, alt string) bool {
	if isLazyPlaceholderImageURLFullDocGo(urlStr) {
		return true
	}
	if reTinyOrAvatarFullDocGo.MatchString(alt + " " + urlStr) {
		return true
	}
	for _, m := range reQueryDimFullDocGo.FindAllStringSubmatch(urlStr, 8) {
		if len(m) >= 2 {
			if dim, err := strconv.Atoi(m[1]); err == nil && dim > 0 && dim <= 4 {
				return true
			}
		}
	}
	return false
}

func isDecorativeOrTinyImageFullDocGo(attrs map[string]string, resolvedSrc string) bool {
	if w, err := strconv.Atoi(strings.TrimSpace(attrs["width"])); err == nil && w > 0 && w < 100 {
		return true
	}
	if h, err := strconv.Atoi(strings.TrimSpace(attrs["height"])); err == nil && h > 0 && h < 100 {
		return true
	}
	hay := attrs["alt"] + " " + attrs["class"] + " " + attrs["id"] + " " + resolvedSrc
	return reTinyOrBadgeImgFullDocGo.MatchString(hay) || isLazyPlaceholderImageURLFullDocGo(resolvedSrc)
}

func formatAnchorMarkdownWithBadgeImagesFullDocGo(inner, baseURL, href string, includeImages bool) string {
	withoutEm := inner
	lowInner := asciiLowerExtractString(inner)
	if strings.Contains(lowInner, "<em") || strings.Contains(lowInner, "<i") ||
		strings.Contains(lowInner, "<strong") || strings.Contains(lowInner, "<b") ||
		strings.Contains(lowInner, "<u") || strings.Contains(lowInner, "<mark") {
		withoutEm = replaceHTMLTagsQuoteAwareLinearFullDocGo(inner, func(t scannedTagFullDocGo) string {
			switch t.tagNameLower {
			case "em", "i", "strong", "b", "u", "mark":
				return ""
			}
			return t.rawTag
		}, 8192, false)
	}
	cleanAnchorText := func(seg string) string {
		if href != "" {
			return cleanInlineHTMLFullDocGo(seg)
		}
		return cleanInlineHTMLMarkdownProseFullDocGo(seg)
	}
	if !includeImages || !strings.Contains(asciiLowerExtractString(withoutEm), "<img") {
		label := cleanAnchorText(withoutEm)
		if label == "" {
			return ""
		}
		if href != "" {
			dupSuf := " (" + href + ")"
			if len(label) > len(dupSuf) && strings.HasSuffix(label, dupSuf) {
				if stripped := strings.TrimSpace(label[:len(label)-len(dupSuf)]); stripped != "" {
					label = stripped
				}
			}
			return "[" + escapeMarkdownLinkLabelGo(label) + "](" + href + ")"
		}
		return label
	}
	type anchorSeg struct {
		text    string
		isBadge bool
	}
	var parts []anchorSeg
	noDbl, noSgl := false, false
	last := 0
	pos := 0
	for pos < len(withoutEm) {
		tag, ok := scanNextHTMLTagQuoteAwareGo(withoutEm, pos, &noDbl, &noSgl)
		if !ok {
			break
		}
		if tag.tagLower == "img" && !tag.isClosing {
			if tag.start > last {
				if txt := cleanAnchorText(withoutEm[last:tag.start]); txt != "" {
					parts = append(parts, anchorSeg{text: txt, isBadge: false})
				}
			}
			if !hasInlineEventHandlerAttrGo(tag.attrs) {
				attrs := parseTagAttrsFullDocGo(tag.attrs)
				srcCand := attrs["src"]
				if srcCand == "" {
					srcCand = attrs["data-src"]
				}
				resolvedSrc := resolveSafeMarkdownHrefOrRelativeFullDocGo(srcCand, baseURL, false)
				alt := sanitizeMarkdownImageAltGo(cleanInlineHTMLFullDocGo(attrs["alt"]))
				if resolvedSrc != "" && !isTinyOrAvatarImageURLFullDocGo(resolvedSrc, alt) {
					parts = append(parts, anchorSeg{text: "![" + alt + "](" + resolvedSrc + ")", isBadge: true})
				}
			}
			last = tag.end
		}
		pos = tag.end
	}
	if last < len(withoutEm) {
		if txt := cleanAnchorText(withoutEm[last:]); txt != "" {
			parts = append(parts, anchorSeg{text: txt, isBadge: false})
		}
	}
	if len(parts) == 0 {
		return ""
	}
	if href != "" {
		dupSuf := " (" + href + ")"
		lastIdx := len(parts) - 1
		if !parts[lastIdx].isBadge && len(parts[lastIdx].text) > len(dupSuf) && strings.HasSuffix(parts[lastIdx].text, dupSuf) {
			stripped := strings.TrimSpace(parts[lastIdx].text[:len(parts[lastIdx].text)-len(dupSuf)])
			if stripped != "" {
				parts[lastIdx].text = stripped
			} else if len(parts) > 1 {
				parts = parts[:lastIdx]
			}
		}
	}
	var out strings.Builder
	for idx, p := range parts {
		if idx > 0 {
			out.WriteByte(' ')
		}
		if href != "" && !p.isBadge {
			out.WriteString(escapeMarkdownLinkLabelGo(p.text))
		} else {
			out.WriteString(p.text)
		}
	}
	joined := out.String()
	if href != "" {
		return "[" + joined + "](" + href + ")"
	}
	return joined
}

// SanitizeScrapedMetadataField sanitizes single-line metadata fields (`Title`, `Description`, `Author`, `SiteName`),
// stripping invisible smuggling characters, collapsing newlines/tabs, neutralizing unsafe Markdown links, and escaping `<` -> `&lt;`.
func SanitizeScrapedMetadataField(raw string, maxLen int) string {
	if raw == "" {
		return ""
	}
	if maxLen <= 0 {
		maxLen = 2000
	}
	bounded := truncateUTF8SafeFullDocGo(raw, maxLen*4)
	clean := SanitizeScrapedMeta(bounded)
	if clean == "" {
		return ""
	}
	if utf8.RuneCountInString(clean) > maxLen {
		clean = sliceRunesMax(clean, maxLen)
		clean = strings.TrimSpace(clean)
		clean = SanitizeScrapedMeta(clean)
	}
	if len(clean) > maxLen {
		clean = strings.TrimSpace(truncateUTF8SafeFullDocGo(clean, maxLen))
		clean = SanitizeScrapedMeta(clean)
	}
	return clean
}

// SanitizeScrapedTimestampField sanitizes ISO/human timestamp metadata fields, neutralizing Markdown/HTML syntax.
func SanitizeScrapedTimestampField(raw string, maxLen int) string {
	if raw == "" {
		return ""
	}
	if maxLen <= 0 {
		maxLen = 128
	}
	s := stripInvisibleSmugglingCharsGo(raw)
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if r <= 0x1F || (r >= 0x7F && r <= 0x9F) || r == '\u2028' || r == '\u2029' {
			sb.WriteByte(' ')
		} else {
			sb.WriteRune(r)
		}
	}
	s = strings.Join(strings.Fields(sb.String()), " ")
	if s == "" {
		return ""
	}
	if len(s) > maxLen {
		s = strings.TrimSpace(truncateUTF8SafeFullDocGo(s, maxLen))
	}
	if strings.Contains(s, "](") || strings.Contains(s, "]:") || strings.Contains(s, "//") {
		s = neutralizeAllUnsafeMarkdownLinksLinearGo(s)
	}
	replacer := strings.NewReplacer(
		"&", "&amp;",
		"<", "&lt;",
		">", "&gt;",
		"[", `\[`,
		"]", `\]`,
		"(", `\(`,
		")", `\)`,
	)
	return replacer.Replace(s)
}

func normalizeFenceLangFullDocGo(raw string) string {
	if raw == "" {
		return ""
	}
	clean := strings.ToLower(strings.TrimSpace(raw))
	clean = strings.TrimPrefix(clean, "language-")
	clean = strings.TrimPrefix(clean, "lang-")
	if clean == "" || !reLangIdentFullDocGo.MatchString(clean) {
		return ""
	}
	if alias, exists := codeLangAliasesFullDocGo[clean]; exists {
		return alias
	}
	return clean
}

func inferCodeFenceLangFullDocGo(preAttrStr, codeAttrStr string) string {
	preAttrs := parseTagAttrsFullDocGo(preAttrStr)
	codeAttrs := parseTagAttrsFullDocGo(codeAttrStr)
	for _, cand := range []string{
		codeAttrs["data-language"],
		codeAttrs["data-lang"],
		codeAttrs["data-wrapper-lang"],
		preAttrs["data-language"],
		preAttrs["data-lang"],
		preAttrs["data-wrapper-lang"],
		codeAttrs["lang"],
		preAttrs["lang"],
	} {
		if norm := normalizeFenceLangFullDocGo(cand); norm != "" {
			return norm
		}
	}
	cCls := codeAttrs["class"]
	if len(cCls) > 512 {
		cCls = cCls[:512]
	}
	pCls := preAttrs["class"]
	if len(pCls) > 512 {
		pCls = pCls[:512]
	}
	classes := cCls + " " + pCls
	for _, rx := range []*lazyRegexp{reClassLang1FullDocGo, reClassLang2FullDocGo, reClassLang3FullDocGo} {
		if m := rx.FindStringSubmatch(classes); len(m) >= 2 {
			if norm := normalizeFenceLangFullDocGo(m[1]); norm != "" {
				return norm
			}
		}
	}
	if reClassRustFullDocGo.MatchString(classes) {
		return "rust"
	}
	if reClassGoDocFullDocGo.MatchString(classes) {
		return "go"
	}
	return ""
}

func cleanHeadingPermalinksFullDocGo(headingText string) string {
	s := headingText
	s = reHeadingEditFullDocGo.ReplaceAllString(s, "")
	s = reHeadingAddedInFullDocGo.ReplaceAllString(s, " ($1)")
	s = reHeadingPilcrowLnkFullDocGo.ReplaceAllString(s, "")
	s = reHeadingTrailSymFullDocGo.ReplaceAllString(s, "")
	return strings.TrimSpace(s)
}

// RedactPIIMarkdownSafe redacts email, SSN, phone, and Luhn-valid payment cards while escaping adjacent
// Markdown link delimiters (`[REDACTED_EMAIL]\(javascript:...)`) so redaction never synthesizes links.
func RedactPIIMarkdownSafe(text string) string {
	return redactPIIMarkdownSafeFullDocGo(text)
}

func redactPIIMarkdownSafeFullDocGo(text string) string {
	if text == "" {
		return text
	}
	out := RedactPII(text)
	if strings.Contains(out, "[REDACTED_") {
		out = reRedactedLinkGuardFullDocGo.ReplaceAllString(out, `$1\$2`)
	}
	return out
}

func isPlaceholderMetaValueFullDocGo(raw string) bool {
	s := strings.TrimSpace(raw)
	if s == "" {
		return true
	}
	if rePlaceholderMetaFullDocGo.MatchString(s) {
		return true
	}
	if strings.ContainsAny(s, "{}") || rePlaceholderHashFullDocGo.MatchString(s) {
		return true
	}
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

func cleanAuthorMetaStringFullDocGo(raw string) string {
	s := reAuthorByPrefixFullDocGo.ReplaceAllString(raw, "")
	s = reAuthorURLFullDocGo.ReplaceAllString(s, "")
	s = reAuthorAndFullDocGo.ReplaceAllString(s, ", ")
	s = reAuthorTrailDashFullDocGo.ReplaceAllString(s, "")
	return strings.Join(strings.Fields(s), " ")
}

func countTextWordsFullDocGo(text string) int {
	return countTextWordsUpToFullDocGo(text, -1)
}

var wordASCIIByteTableFullDocGo = func() [256]bool {
	var t [256]bool
	for c := 'a'; c <= 'z'; c++ {
		t[c] = true
	}
	for c := 'A'; c <= 'Z'; c++ {
		t[c] = true
	}
	for c := '0'; c <= '9'; c++ {
		t[c] = true
	}
	t['_'] = true
	t['\''] = true
	t['-'] = true
	return t
}()

func countTextWordsUpToFullDocGo(text string, limit int) int {
	n := len(text)
	if n == 0 {
		return 0
	}
	tbl := &wordASCIIByteTableFullDocGo
	words := 0
	inWord := false
	i := 0
	if limit <= 0 {
		for i < n {
			b := text[i]
			if b < 0x80 {
				isW := tbl[b]
				if isW {
					if !inWord {
						words++
						inWord = true
					}
				} else {
					inWord = false
				}
				i++
				continue
			}
			r, w := utf8.DecodeRuneInString(text[i:])
			if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\'' || r == '-' {
				if !inWord {
					words++
					inWord = true
				}
			} else {
				inWord = false
			}
			i += w
		}
		return words
	}
	for i < n {
		b := text[i]
		if b < 0x80 {
			if tbl[b] {
				if !inWord {
					words++
					if words >= limit {
						return words
					}
					inWord = true
				}
			} else {
				inWord = false
			}
			i++
			continue
		}
		r, w := utf8.DecodeRuneInString(text[i:])
		if unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '\'' || r == '-' {
			if !inWord {
				words++
				if words >= limit {
					return words
				}
				inWord = true
			}
		} else {
			inWord = false
		}
		i += w
	}
	return words
}

func collapseHorizontalSpaceRunFullDocGo(s string) string {
	if !strings.Contains(s, "  ") && strings.IndexByte(s, '\t') < 0 && strings.IndexByte(s, '\r') < 0 && strings.IndexByte(s, '\f') < 0 && strings.IndexByte(s, '\v') < 0 {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	prevSpace := false
	for i := 0; i < len(s); i++ {
		b := s[i]
		if b == ' ' || b == '\t' || b == '\r' || b == '\f' || b == '\v' {
			if !prevSpace {
				sb.WriteByte(' ')
				prevSpace = true
			}
			continue
		}
		prevSpace = false
		sb.WriteByte(b)
	}
	return sb.String()
}

// ExtractLargestURLFromSrcset selects the highest-resolution candidate URL from an HTML `srcset` attribute (`1200w`, `2x`, etc.),
// preserving commas inside CDN transform paths (e.g. Cloudinary `w_800,q_auto`) that lack post-comma whitespace.
func ExtractLargestURLFromSrcset(srcset string) string {
	s := strings.TrimSpace(srcset)
	if s == "" {
		return ""
	}
	// Split strictly on `,` followed by >=1 whitespace char + non-whitespace so commas inside URLs survive.
	var entries []string
	start := 0
	n := len(s)
	for i := 0; i < n; i++ {
		if s[i] == ',' {
			j := i + 1
			for j < n && isASCIIWhitespaceByte(s[j]) {
				j++
			}
			if j > i+1 && j < n {
				entries = append(entries, s[start:i])
				start = j
				i = j - 1
			}
		}
	}
	entries = append(entries, s[start:])

	bestURL := ""
	bestScore := -1.0
	for _, rawEntry := range entries {
		fields := strings.Fields(strings.TrimSpace(rawEntry))
		if len(fields) == 0 {
			continue
		}
		cand := strings.TrimSpace(strings.TrimRight(fields[0], ","))
		if cand == "" || strings.HasPrefix(asciiLowerExtractString(cand[:minInt(len(cand), 6)]), "data:") {
			continue
		}
		score := 100.0
		if len(fields) >= 2 {
			desc := asciiLowerExtractString(strings.TrimRight(fields[1], ","))
			if len(desc) >= 2 && (desc[len(desc)-1] == 'w' || desc[len(desc)-1] == 'x') {
				unit := desc[len(desc)-1]
				if num, err := strconv.ParseFloat(desc[:len(desc)-1], 64); err == nil && num > 0 {
					if unit == 'w' {
						score = num
					} else {
						score = num * 1000.0
					}
				}
			}
		}
		if score >= bestScore {
			bestScore = score
			bestURL = cand
		}
	}
	return bestURL
}

func flattenJsonLdEntitiesFullDocGo(rawHTML string) []map[string]any {
	var entities []map[string]any
	var visit func(node any, depth int)
	visit = func(node any, depth int) {
		if node == nil || depth > 6 {
			return
		}
		switch v := node.(type) {
		case []any:
			for _, item := range v {
				visit(item, depth+1)
			}
		case map[string]any:
			entities = append(entities, v)
			if graph, ok := v["@graph"].([]any); ok {
				visit(graph, depth+1)
			}
		}
	}
	if indexFoldASCIIExtract(rawHTML, "ld+json") >= 0 ||
		indexFoldASCIIExtract(rawHTML, "ld&#x2b;json") >= 0 ||
		indexFoldASCIIExtract(rawHTML, "ld&#43;json") >= 0 {
		src := truncateUTF8SafeFullDocGo(rawHTML, maxHTMLScanCharsFullDocGo)
		n := len(src)
		pos := 0
		for pos < n {
			rel := indexFoldASCIIExtract(src[pos:], "<script")
			if rel < 0 {
				break
			}
			lt := pos + rel
			afterIdx := lt + 7
			if afterIdx >= n {
				break
			}
			after := src[afterIdx]
			if !isTagNameBoundaryByteFullDocGo(after) {
				pos = afterIdx
				continue
			}
			openEnd := -1
			var quote byte
			for cur := afterIdx; cur < n; cur++ {
				ch := src[cur]
				if quote != 0 {
					if ch == quote {
						quote = 0
					}
				} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(src, cur) {
					quote = ch
				} else if ch == '>' {
					openEnd = cur + 1
					break
				}
			}
			if openEnd < 0 {
				break
			}
			closePos := findNextValidCloseTagFoldGo(src, "</script", openEnd)
			if closePos < openEnd {
				break
			}
			attrStr := src[afterIdx : openEnd-1]
			if indexFoldASCIIExtract(attrStr, "ld+json") >= 0 ||
				indexFoldASCIIExtract(attrStr, "ld&#x2b;json") >= 0 ||
				indexFoldASCIIExtract(attrStr, "ld&#43;json") >= 0 {
				attrs := parseTagAttrsFullDocGo(attrStr)
				if IsJSONLDScriptAttr("type=\"" + attrs["type"] + "\"") {
					var parsed any
					if err := json.Unmarshal([]byte(strings.TrimSpace(src[openEnd:closePos])), &parsed); err == nil {
						visit(parsed, 0)
					}
				}
			}
			if gtRel := strings.IndexByte(src[closePos+8:], '>'); gtRel >= 0 {
				pos = closePos + 8 + gtRel + 1
			} else {
				pos = closePos + 8
			}
		}
	}
	return entities
}

type schemaMetaResultFullDocGo struct {
	author        string
	publishedTime string
	modifiedTime  string
	siteName      string
	articleBody   string
}

func extractSchemaMetadataAndBodyFullDocGo(entities []map[string]any, baseURL string) schemaMetaResultFullDocGo {
	var res schemaMetaResultFullDocGo
	var extractAuthors func(raw any) []string
	extractAuthors = func(raw any) []string {
		switch v := raw.(type) {
		case string:
			c := cleanAuthorMetaStringFullDocGo(v)
			if c != "" && !isPlaceholderMetaValueFullDocGo(c) {
				return []string{c}
			}
		case []any:
			var out []string
			for _, item := range v {
				out = append(out, extractAuthors(item)...)
			}
			return out
		case map[string]any:
			if name, ok := v["name"].(string); ok {
				c := cleanAuthorMetaStringFullDocGo(name)
				if c != "" && !isPlaceholderMetaValueFullDocGo(c) {
					return []string{c}
				}
			}
		}
		return nil
	}

	for _, ent := range entities {
		if isEmbeddedMediaSchemaEntityGo(ent, baseURL) {
			continue
		}
		if res.author == "" && ent["author"] != nil {
			rawNames := extractAuthors(ent["author"])
			seen := make(map[string]bool)
			var uniq []string
			for _, nm := range rawNames {
				if !seen[nm] {
					seen[nm] = true
					uniq = append(uniq, nm)
					if len(uniq) >= 8 {
						break
					}
				}
			}
			if len(uniq) > 0 {
				res.author = strings.Join(uniq, ", ")
			}
		}
		if res.publishedTime == "" {
			if dp, ok := ent["datePublished"].(string); ok && !isPlaceholderMetaValueFullDocGo(dp) {
				res.publishedTime = strings.TrimSpace(dp)
			}
		}
		if res.modifiedTime == "" {
			if dm, ok := ent["dateModified"].(string); ok && !isPlaceholderMetaValueFullDocGo(dm) {
				res.modifiedTime = strings.TrimSpace(dm)
			}
		}
		if res.siteName == "" {
			cand := ""
			if pub, ok := ent["publisher"].(map[string]any); ok {
				if pn, ok := pub["name"].(string); ok {
					cand = pn
				}
			}
			if cand == "" {
				tStr := strings.ToLower(jsonScalarToString(ent["@type"]))
				if tStr == "website" {
					if nm, ok := ent["name"].(string); ok {
						cand = nm
					}
				}
			}
			if cand != "" && !isPlaceholderMetaValueFullDocGo(cand) {
				res.siteName = strings.TrimSpace(cand)
			}
		}
		bodyCand := ""
		if ab, ok := ent["articleBody"].(string); ok {
			bodyCand = strings.TrimSpace(ab)
		} else if tx, ok := ent["text"].(string); ok {
			tLower := strings.ToLower(jsonScalarToString(ent["@type"]))
			if strings.Contains(tLower, "article") || strings.Contains(tLower, "posting") ||
				strings.Contains(tLower, "question") || strings.Contains(tLower, "answer") {
				bodyCand = strings.TrimSpace(tx)
			}
		}
		if bodyCand != "" && len(bodyCand) > len(res.articleBody) {
			res.articleBody = bodyCand
		}
	}
	return res
}

type parsedSimpleSelectorFullDocGo struct {
	tag string
	id  string
	cls string
}

func parseSimpleSelectorListFullDocGo(rawSelectors []string) []parsedSimpleSelectorFullDocGo {
	if len(rawSelectors) == 0 {
		return nil
	}
	limit := len(rawSelectors)
	if limit > 25 {
		limit = 25
	}
	var out []parsedSimpleSelectorFullDocGo
	for _, raw := range rawSelectors[:limit] {
		s := strings.TrimSpace(raw)
		if s == "" || len(s) > 80 {
			continue
		}
		m := reSimpleSelectorFullDocGo.FindStringSubmatch(s)
		if len(m) < 4 || (m[1] == "" && m[2] == "" && m[3] == "") {
			continue
		}
		out = append(out, parsedSimpleSelectorFullDocGo{
			tag: strings.ToLower(m[1]),
			id:  strings.ToLower(m[2]),
			cls: strings.ToLower(m[3]),
		})
	}
	return out
}

func tagMatchesSimpleSelectorsFullDocGo(tagLower, attrStr string, selectors []parsedSimpleSelectorFullDocGo) bool {
	if len(selectors) == 0 {
		return false
	}
	var parsedAttrs map[string]string
	var classSet map[string]bool
	for _, sel := range selectors {
		if sel.tag != "" && sel.tag != tagLower {
			continue
		}
		if sel.id != "" || sel.cls != "" {
			if parsedAttrs == nil {
				parsedAttrs = parseTagAttrsFullDocGo(attrStr)
			}
			if sel.id != "" && strings.ToLower(strings.TrimSpace(parsedAttrs["id"])) != sel.id {
				continue
			}
			if sel.cls != "" {
				if classSet == nil {
					classSet = make(map[string]bool)
					for _, tok := range strings.Fields(strings.ToLower(parsedAttrs["class"])) {
						classSet[tok] = true
					}
				}
				if !classSet[sel.cls] {
					continue
				}
			}
		}
		return true
	}
	return false
}

func applyIncludeAndExcludeTagSelectorsFullDocGo(rawHTML string, includeTags, excludeTags []string) string {
	out := truncateUTF8SafeFullDocGo(rawHTML, maxHTMLScanCharsFullDocGo)
	parsedInclude := parseSimpleSelectorListFullDocGo(includeTags)
	if len(parsedInclude) > 0 {
		type spanRange struct{ start, end int }
		var matched []spanRange
		matchTag := ""
		matchDepth := 0
		matchStart := 0
		src := out
		scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
			tLower := tag.tagNameLower
			isSelf := !tag.isClosing && (voidHTMLTagsFullDocGo[tLower] || tag.isSelfClosing)
			if matchDepth > 0 {
				if tLower == matchTag {
					if tag.isClosing {
						matchDepth--
						if matchDepth == 0 {
							matched = append(matched, spanRange{matchStart, tag.end})
						}
					} else if !isSelf {
						matchDepth++
					}
				}
				return true
			}
			if !tag.isClosing && tagMatchesSimpleSelectorsFullDocGo(tLower, tag.attrs, parsedInclude) {
				if isSelf {
					matched = append(matched, spanRange{tag.index, tag.end})
				} else {
					matchTag = tLower
					matchDepth = 1
					matchStart = tag.index
				}
			}
			return true
		}, maxHTMLScanCharsFullDocGo, false)
		if matchDepth > 0 {
			matched = append(matched, spanRange{matchStart, len(src)})
		}
		if len(matched) > 0 {
			parts := make([]string, len(matched))
			for i, r := range matched {
				parts[i] = src[r.start:r.end]
			}
			out = strings.Join(parts, "\n\n")
		}
	}

	parsedExclude := parseSimpleSelectorListFullDocGo(excludeTags)
	if len(parsedExclude) > 0 {
		var chunks []string
		lastKeepIdx := 0
		skipTag := ""
		skipDepth := 0
		skipStartIdx := 0
		src := out
		scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
			tLower := tag.tagNameLower
			isSelf := !tag.isClosing && (voidHTMLTagsFullDocGo[tLower] || tag.isSelfClosing)
			if skipDepth > 0 {
				if tLower == skipTag {
					if tag.isClosing {
						skipDepth--
						if skipDepth == 0 {
							lastKeepIdx = tag.end
						}
					} else if !isSelf {
						skipDepth++
					}
				}
				return true
			}
			if !tag.isClosing && tagMatchesSimpleSelectorsFullDocGo(tLower, tag.attrs, parsedExclude) {
				chunks = append(chunks, src[lastKeepIdx:tag.index])
				if isSelf {
					lastKeepIdx = tag.end
				} else {
					skipTag = tLower
					skipDepth = 1
					skipStartIdx = tag.index
				}
			}
			return true
		}, maxHTMLScanCharsFullDocGo, false)
		if len(chunks) > 0 || skipDepth > 0 {
			if skipDepth > 0 {
				chunks = append(chunks, src[skipStartIdx:])
			} else if lastKeepIdx < len(src) {
				chunks = append(chunks, src[lastKeepIdx:])
			}
			out = strings.Join(chunks, "")
		}
	}
	return out
}

func extractBalancedRoleMainHTMLFullDocGo(rawHTML string) (string, bool) {
	if indexFoldASCIIExtract(rawHTML, "role") < 0 {
		return "", false
	}
	targetTag := ""
	contentStart := -1
	depth := 0
	var matched string
	found := false

	scanHTMLTagsLinearFullDocGo(rawHTML, func(tag scannedTagFullDocGo) bool {
		if tag.tagNameLower != "div" && tag.tagNameLower != "section" {
			return true
		}
		if targetTag == "" {
			if tag.isClosing || tag.isSelfClosing {
				return true
			}
			attrs := parseTagAttrsFullDocGo(tag.attrs)
			if strings.EqualFold(strings.TrimSpace(attrs["role"]), "main") {
				targetTag = tag.tagNameLower
				contentStart = tag.end
				depth = 1
			}
			return true
		}
		if tag.tagNameLower != targetTag {
			return true
		}
		if tag.isClosing {
			depth--
			if depth == 0 {
				matched = rawHTML[contentStart:tag.index]
				found = true
				return false
			}
		} else if !tag.isSelfClosing {
			depth++
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)
	return matched, found
}

func shouldStripSubtreeOpenTagFullDocGo(tagLower, attrStr string) bool {
	if attrStr == "" || tagLower == "html" || tagLower == "body" || tagLower == "main" || tagLower == "article" {
		return false
	}
	lowAttr := asciiLowerExtractString(attrStr)
	if !strings.Contains(lowAttr, "hidden") && !strings.Contains(lowAttr, "style") &&
		!strings.Contains(lowAttr, "role") && !strings.Contains(lowAttr, "class") && !strings.Contains(lowAttr, "aria-hidden") {
		return false
	}
	attrs := parseTagAttrsFullDocGo(attrStr)
	if hv, hasHidden := attrs["hidden"]; hasHidden {
		hvLower := strings.ToLower(strings.TrimSpace(hv))
		if hvLower != "false" && hvLower != "0" {
			return true
		}
	}
	if styleVal := attrs["style"]; styleVal != "" {
		if !strings.Contains(lowAttr, "mwe-math") && !strings.Contains(lowAttr, "katex-mathml") && !strings.Contains(lowAttr, "mjx-assistive") {
			if reStyleHiddenFullDocGo.MatchString(styleVal) || isHiddenInlineStyleGo(styleVal) {
				return true
			}
		}
	}
	if roleVal := strings.ToLower(strings.TrimSpace(attrs["role"])); nonContentRolesFullDocGo[roleVal] {
		return true
	}
	if (tagLower == "span" || tagLower == "i" || tagLower == "bdi" || tagLower == "p") && strings.EqualFold(strings.TrimSpace(attrs["aria-hidden"]), "true") {
		return true
	}
	if classVal := strings.TrimSpace(attrs["class"]); classVal != "" {
		tokens := strings.Fields(strings.ToLower(classVal))
		hasDNoneOrTw := false
		for _, tok := range tokens {
			if alwaysHiddenOrChromeClassesFullDocGo[tok] {
				return true
			}
			if tok == "d-none" || tok == "tw-hidden" {
				hasDNoneOrTw = true
			}
		}
		if hasDNoneOrTw && !reResponsiveShowFullDocGo.MatchString(classVal) {
			return true
		}
	}
	return false
}

func stripHiddenAndChromeSubtreesFullDocGo(rawHTML string) string {
	src := truncateUTF8SafeFullDocGo(rawHTML, maxHTMLScanCharsFullDocGo)
	if indexFoldASCIIExtract(src, "class") < 0 &&
		!containsAnyFoldASCIIExtract(src, "hidden", "style", "role") {
		return src
	}
	var chunks []string
	lastKeepIdx := 0
	skipTag := ""
	skipDepth := 0
	skipStartIdx := 0
	menuChecks := 0
	revealEnd := 0 // end of the kept scroll-reveal listing the scan is in

	scanHTMLTagsLinearFullDocGo(src, func(tag scannedTagFullDocGo) bool {
		tLower := tag.tagNameLower
		isSelf := !tag.isClosing && (voidHTMLTagsFullDocGo[tLower] || tag.isSelfClosing)
		if skipDepth > 0 {
			if tLower == skipTag {
				if tag.isClosing {
					skipDepth--
					if skipDepth == 0 {
						lastKeepIdx = tag.end
					}
				} else if !isSelf {
					skipDepth++
				}
			}
			return true
		}
		if !tag.isClosing && (shouldStripSubtreeOpenTagFullDocGo(tLower, tag.attrs) || isMobileMenuElementGo(src, tag, &menuChecks)) {
			if !isSelf && isRevealStartElementGo(tLower, tag.attrs) {
				if tag.index < revealEnd {
					return true
				}
				if revealEnd = revealListingEndGo(src, tag); revealEnd > 0 {
					return true
				}
			}
			chunks = append(chunks, src[lastKeepIdx:tag.index])
			if isSelf {
				lastKeepIdx = tag.end
			} else {
				skipTag = tLower
				skipDepth = 1
				skipStartIdx = tag.index
			}
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)

	if len(chunks) == 0 && skipDepth == 0 {
		return src
	}
	if skipDepth > 0 {
		chunks = append(chunks, src[skipStartIdx:])
	} else if lastKeepIdx < len(src) {
		chunks = append(chunks, src[lastKeepIdx:])
	}
	return strings.Join(chunks, "")
}

type substackPreloadFullDocGo struct {
	title         string
	subtitle      string
	author        string
	publishedTime string
	bodyHTML      string
}

func extractSubstackPreloadDataFullDocGo(rawHTML string) *substackPreloadFullDocGo {
	if !strings.Contains(rawHTML, "preloads-json") && !(strings.Contains(rawHTML, "window._preloads") && strings.Contains(rawHTML, "body_html")) {
		return nil
	}
	readFromData := func(data any) *substackPreloadFullDocGo {
		d, ok := data.(map[string]any)
		if !ok {
			return nil
		}
		var post map[string]any
		if p, ok := d["post"].(map[string]any); ok {
			post = p
		} else if fd, ok := d["feedData"].(map[string]any); ok {
			if ip, ok := fd["initialPost"].(map[string]any); ok {
				post, _ = ip["post"].(map[string]any)
			}
		}
		if post == nil {
			return nil
		}
		bodyHTML, _ := post["body_html"].(string)
		bodyHTML = strings.TrimSpace(bodyHTML)
		title, _ := post["title"].(string)
		title = strings.TrimSpace(title)
		subtitle, _ := post["subtitle"].(string)
		subtitle = strings.TrimSpace(subtitle)
		pubTime, _ := post["post_date"].(string)
		pubTime = strings.TrimSpace(pubTime)
		author := ""
		if bylines, ok := post["publishedBylines"].([]any); ok && len(bylines) > 0 {
			if b0, ok := bylines[0].(map[string]any); ok {
				if nm, ok := b0["name"].(string); ok {
					author = strings.TrimSpace(nm)
				}
			}
		}
		if bodyHTML == "" && title == "" {
			return nil
		}
		return &substackPreloadFullDocGo{
			title:         title,
			subtitle:      subtitle,
			author:        author,
			publishedTime: pubTime,
			bodyHTML:      bodyHTML,
		}
	}

	if strings.Contains(rawHTML, "preloads-json") {
		preloadStr := ""
		replaceHTMLTagBlocksLinearFullDocGo(rawHTML, "script", func(_, attrStr, inner string) string {
			if preloadStr == "" && strings.EqualFold(parseTagAttrsFullDocGo(attrStr)["id"], "preloads-json") {
				preloadStr = inner
			}
			return ""
		}, maxHTMLScanCharsFullDocGo)
		if preloadStr != "" {
			var parsed any
			if err := json.Unmarshal([]byte(preloadStr), &parsed); err == nil {
				if res := readFromData(parsed); res != nil {
					return res
				}
			}
		}
	}

	if markerIdx := strings.Index(rawHTML, "window._preloads"); markerIdx >= 0 {
		const parsePrefix = `JSON.parse("`
		relParse := strings.Index(rawHTML[markerIdx:], parsePrefix)
		if relParse >= 0 && relParse < 200 {
			start := markerIdx + relParse + len(parsePrefix)
			maxEnd := start + 1_500_000
			if maxEnd > len(rawHTML) {
				maxEnd = len(rawHTML)
			}
			i := start
			for i < maxEnd {
				if rawHTML[i] == '\\' {
					i += 2
				} else if rawHTML[i] == '"' {
					break
				} else {
					i++
				}
			}
			if i < maxEnd {
				var jsonStr string
				if err := json.Unmarshal([]byte(`"`+rawHTML[start:i]+`"`), &jsonStr); err == nil {
					var parsed any
					if err := json.Unmarshal([]byte(jsonStr), &parsed); err == nil {
						if res := readFromData(parsed); res != nil {
							return res
						}
					}
				}
			}
		}
	}
	return nil
}

func hasClassTokenFullDocGo(attrStr, tokenLower string) bool {
	cls := strings.ToLower(parseTagAttrsFullDocGo(attrStr)["class"])
	if cls == "" {
		return false
	}
	for _, tok := range strings.Fields(cls) {
		if tok == tokenLower {
			return true
		}
	}
	return false
}

func findFirstClassSubtreeLinearFullDocGo(rawHTML string, tagNames []string, classTokenLower string) (inner string, endIdx int, ok bool) {
	tagSet := make(map[string]bool, len(tagNames))
	for _, t := range tagNames {
		tagSet[t] = true
	}
	matchTag := ""
	depth := 0
	innerStart := -1
	scanHTMLTagsLinearFullDocGo(rawHTML, func(tag scannedTagFullDocGo) bool {
		if !tagSet[tag.tagNameLower] {
			return true
		}
		if matchTag == "" {
			if tag.isClosing || tag.isSelfClosing {
				return true
			}
			if hasClassTokenFullDocGo(tag.attrs, classTokenLower) {
				matchTag = tag.tagNameLower
				depth = 1
				innerStart = tag.end
			}
			return true
		}
		if tag.tagNameLower != matchTag {
			return true
		}
		if tag.isClosing {
			depth--
			if depth == 0 {
				inner = rawHTML[innerStart:tag.index]
				endIdx = tag.end
				ok = true
				return false
			}
		} else if !tag.isSelfClosing {
			depth++
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)
	return inner, endIdx, ok
}

func findFirstAnchorInFragmentFullDocGo(frag string) (href, text string, ok bool) {
	replacePairedHTMLElementsLinearFullDocGo(frag, []string{"a"}, func(_, _, attrStr, inner string) string {
		if !ok {
			attrs := parseTagAttrsFullDocGo(attrStr)
			href = attrs["href"]
			text = cleanInlineHTMLFullDocGo(inner)
			ok = true
		}
		return ""
	}, 24000, 4000)
	return href, text, ok
}

func findHNAuthorInFragmentFullDocGo(frag string) string {
	author := ""
	replacePairedHTMLElementsLinearFullDocGo(frag, []string{"a"}, func(_, _, attrStr, inner string) string {
		if author == "" {
			attrs := parseTagAttrsFullDocGo(attrStr)
			href := attrs["href"]
			if strings.HasPrefix(href, "user?id=") || hasClassTokenFullDocGo(attrStr, "hnuser") {
				if c := cleanInlineHTMLFullDocGo(inner); c != "" {
					author = c
				}
			}
		}
		return ""
	}, 32000, 1000)
	return author
}

func findSpanAttrInFragmentFullDocGo(frag, classTokenLower, attrNameLower string) string {
	val := ""
	scanHTMLTagsLinearFullDocGo(frag, func(tag scannedTagFullDocGo) bool {
		if !tag.isClosing && tag.tagNameLower == "span" && hasClassTokenFullDocGo(tag.attrs, classTokenLower) {
			val = parseTagAttrsFullDocGo(tag.attrs)[attrNameLower]
			return false
		}
		return true
	}, 32000, false)
	return val
}

func hnFragmentToMarkdownFullDocGo(fragHTML, baseURL string) string {
	var codeBlocks []string
	s := fragHTML
	if strings.Contains(fragHTML, "reply") {
		s = replacePairedHTMLElementsLinearFullDocGo(fragHTML, []string{"div"}, func(full, _, attrStr, _ string) string {
			if hasClassTokenFullDocGo(attrStr, "reply") {
				return ""
			}
			return full
		}, maxHTMLScanCharsFullDocGo, maxHTMLScanCharsFullDocGo)
	}
	s = replacePairedHTMLElementsLinearFullDocGo(s, []string{"pre"}, func(_, _, _, inner string) string {
		clean := strings.TrimRight(DecodeHTMLEntities(stripHTMLTagsQuoteAwareLinearFullDocGo(inner, "", maxHTMLScanCharsFullDocGo)), " \t\r\n")
		idx := len(codeBlocks)
		codeBlocks = append(codeBlocks, "\n\n"+MakeSafeCodeFence(clean, "", false)+"\n\n")
		return "@@HNCODE_" + strconv.Itoa(idx) + "@@"
	}, maxHTMLScanCharsFullDocGo, maxHTMLScanCharsFullDocGo)
	s = replacePairedHTMLElementsLinearFullDocGo(s, []string{"code"}, func(_, _, _, c string) string {
		span := formatInlineCodeSpanGo(cleanInlineHTMLFullDocGo(c))
		if span == "" {
			return ""
		}
		idx := len(codeBlocks)
		codeBlocks = append(codeBlocks, span)
		return "@@HNCODE_" + strconv.Itoa(idx) + "@@"
	}, maxHTMLScanCharsFullDocGo, maxHTMLScanCharsFullDocGo)
	s = replacePairedHTMLElementsLinearFullDocGo(s, []string{"a"}, func(_, _, attrStr, inner string) string {
		attrs := parseTagAttrsFullDocGo(attrStr)
		href := resolveHTTPSHrefFullDocGo(attrs["href"], baseURL, true)
		var label string
		if href != "" {
			label = cleanInlineHTMLFullDocGo(inner)
		} else {
			label = cleanInlineHTMLMarkdownProseFullDocGo(inner)
		}
		if label == "" {
			return href
		}
		if href != "" {
			dupSuf := " (" + href + ")"
			if len(label) > len(dupSuf) && strings.HasSuffix(label, dupSuf) {
				if stripped := strings.TrimSpace(label[:len(label)-len(dupSuf)]); stripped != "" {
					label = stripped
				}
			}
			return "[" + escapeMarkdownLinkLabelGo(label) + "](" + href + ")"
		}
		return label
	}, maxHTMLScanCharsFullDocGo, 16384)
	s = replacePairedHTMLElementsLinearFullDocGo(s, []string{"i", "em"}, func(_, _, _, inner string) string {
		t := cleanInlineHTMLFullDocGo(inner)
		if t == "" {
			return ""
		}
		return "*" + t + "*"
	}, maxHTMLScanCharsFullDocGo, 16384)
	s = replaceHTMLOpenTagsLinearFullDocGo(s, []string{"p", "br"}, func(t scannedTagFullDocGo) string {
		if t.tagNameLower == "p" {
			return "\n\n"
		}
		return "\n"
	}, maxHTMLScanCharsFullDocGo)
	s = stripHTMLTagsQuoteAwareLinearFullDocGo(s, "", maxHTMLScanCharsFullDocGo)
	s = DecodeHTMLEntities(s)
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = reSpaceRun.ReplaceAllString(strings.TrimSpace(l), " ")
	}
	s = collapseExcessBlankLinesGo(strings.TrimSpace(strings.Join(lines, "\n")))
	return reSentinelHnCodeFullDocGo.ReplaceAllStringFunc(s, func(m string) string {
		sub := reSentinelHnCodeFullDocGo.FindStringSubmatch(m)
		if len(sub) >= 2 {
			if idx, err := strconv.Atoi(sub[1]); err == nil && idx >= 0 && idx < len(codeBlocks) {
				block := codeBlocks[idx]
				codeBlocks[idx] = "" // only once, see replaceSentinelPrefixFullDocGo
				return block
			}
		}
		return ""
	})
}

func extractHNCommentsFromHTMLFullDocGo(afterHeaderHTML, hnBase string) []string {
	if !strings.Contains(afterHeaderHTML, "comtr") {
		return nil
	}
	type comRow struct {
		attrs map[string]string
		inner string
	}
	var comRows []comRow
	comDepth := 0
	comInnerStart := -1
	var comAttrs map[string]string
	scanHTMLTagsLinearFullDocGo(afterHeaderHTML, func(tag scannedTagFullDocGo) bool {
		if tag.tagNameLower != "tr" {
			return true
		}
		if comDepth == 0 {
			if !tag.isClosing && !tag.isSelfClosing && hasClassTokenFullDocGo(tag.attrs, "comtr") {
				parsed := parseTagAttrsFullDocGo(tag.attrs)
				if !hasClassTokenFullDocGo(tag.attrs, "noshow") {
					comDepth = 1
					comInnerStart = tag.end
					comAttrs = parsed
				}
			}
			return true
		}
		if tag.isClosing {
			comDepth--
			if comDepth == 0 {
				if tag.index-comInnerStart <= 32000 {
					comRows = append(comRows, comRow{attrs: comAttrs, inner: afterHeaderHTML[comInnerStart:tag.index]})
					if len(comRows) >= 120 {
						return false
					}
				}
			}
		} else if !tag.isSelfClosing {
			comDepth++
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)

	var commentItems []string
	seenIDs := make(map[string]bool)
	for _, cr := range comRows {
		cid := cr.attrs["id"]
		if cid != "" {
			if seenIDs[cid] {
				continue
			}
			seenIDs[cid] = true
		}
		rowHTML := cr.inner
		px := 0
		if strings.Contains(rowHTML, "ind") {
			if indInner, _, ok := findFirstClassSubtreeLinearFullDocGo(rowHTML, []string{"td"}, "ind"); ok {
				scanHTMLTagsLinearFullDocGo(indInner, func(t scannedTagFullDocGo) bool {
					if !t.isClosing && t.tagNameLower == "img" {
						if w, err := strconv.Atoi(strings.TrimSpace(parseTagAttrsFullDocGo(t.attrs)["width"])); err == nil {
							px = w
						}
						return false
					}
					return true
				}, 1024, false)
			}
		}
		depth := (px + 20) / 40
		if depth < 0 {
			depth = 0
		} else if depth > 5 {
			depth = 5
		}
		cAuthor := findHNAuthorInFragmentFullDocGo(rowHTML)
		if cAuthor == "" {
			cAuthor = "[deleted]"
		}
		cDate := ""
		if strings.Contains(rowHTML, "age") {
			ageTitle := findSpanAttrInFragmentFullDocGo(rowHTML, "age", "title")
			cDate = strings.Split(ageTitle, "T")[0]
		}
		if !strings.Contains(rowHTML, "commtext") {
			continue
		}
		commInner, _, ok := findFirstClassSubtreeLinearFullDocGo(rowHTML, []string{"div", "span"}, "commtext")
		if !ok || commInner == "" {
			continue
		}
		cBody := hnFragmentToMarkdownFullDocGo(commInner, hnBase)
		if cBody == "" || cBody == "[dead]" || cBody == "[flagged]" {
			continue
		}
		indent := strings.Repeat("  ", depth)
		bodyLines := strings.Split(cBody, "\n")
		for idx := 1; idx < len(bodyLines); idx++ {
			if bodyLines[idx] != "" {
				bodyLines[idx] = indent + "  " + bodyLines[idx]
			}
		}
		header := "**" + cAuthor + "**"
		if cDate != "" {
			header += " *(" + cDate + ")*"
		}
		commentItems = append(commentItems, indent+"- "+header+": "+strings.Join(bodyLines, "\n"))
	}
	return commentItems
}

func normalizeLatexSourceFullDocGo(rawTex string) string {
	tex := strings.TrimSpace(DecodeHTMLEntities(rawTex))
	if m := reWikiDisplayStyleFullDocGo.FindStringSubmatch(tex); len(m) >= 2 {
		tex = strings.TrimSpace(m[1])
	}
	return tex
}

func mapCalloutTypeToGFMFullDocGo(rawType string) string {
	switch strings.ToLower(strings.TrimSpace(rawType)) {
	case "tip", "hint", "success":
		return "TIP"
	case "important":
		return "IMPORTANT"
	case "warning", "warn", "attention":
		return "WARNING"
	case "caution", "danger", "error", "bug", "failure":
		return "CAUTION"
	default:
		return "NOTE"
	}
}

func convertCalloutsLinearFullDocGo(rawHTML string, stashInline func(string) string) string {
	if indexFoldASCIIExtract(rawHTML, "markdown-alert-") < 0 &&
		indexFoldASCIIExtract(rawHTML, "admonition") < 0 &&
		indexFoldASCIIExtract(rawHTML, "starlight-aside--") < 0 &&
		indexFoldASCIIExtract(rawHTML, "data-callout") < 0 &&
		indexFoldASCIIExtract(rawHTML, "custom-block") < 0 {
		return rawHTML
	}

	var chunks []string
	lastIdx := 0
	matchTag := ""
	matchAttr := ""
	innerStart := 0
	depth := 0

	scanHTMLTagsLinearFullDocGo(rawHTML, func(tag scannedTagFullDocGo) bool {
		if tag.tagNameLower != "div" && tag.tagNameLower != "aside" {
			return true
		}
		if depth == 0 {
			if tag.isClosing || tag.isSelfClosing {
				return true
			}
			lowAttr := asciiLowerExtractString(tag.attrs)
			if !strings.Contains(lowAttr, "markdown-alert-") &&
				!strings.Contains(lowAttr, "admonition") &&
				!strings.Contains(lowAttr, "starlight-aside--") &&
				!strings.Contains(lowAttr, "data-callout") &&
				!strings.Contains(lowAttr, "custom-block") {
				return true
			}
			attrs := parseTagAttrsFullDocGo(tag.attrs)
			cls := strings.ToLower(attrs["class"])
			isCallout := attrs["data-callout"] != "" ||
				strings.Contains(cls, "markdown-alert-") ||
				strings.Contains(cls, "admonition") ||
				strings.Contains(cls, "starlight-aside--") ||
				hasClassTokenFullDocGo(tag.attrs, "custom-block")
			if !isCallout {
				return true
			}
			matchTag = tag.tagNameLower
			matchAttr = tag.attrs
			innerStart = tag.end
			chunks = append(chunks, rawHTML[lastIdx:tag.index])
			lastIdx = tag.index
			depth = 1
			return true
		}
		if tag.tagNameLower != matchTag {
			return true
		}
		if tag.isClosing {
			depth--
			if depth == 0 {
				inner := rawHTML[innerStart:tag.index]
				if len(inner) <= 12000 {
					attrs := parseTagAttrsFullDocGo(matchAttr)
					cls := strings.ToLower(attrs["class"])
					rawType := attrs["data-callout"]
					if rawType == "" {
						if m := reCalloutClassTypeFullDocGo.FindStringSubmatch(cls); len(m) >= 5 {
							for _, grp := range m[1:5] {
								if grp != "" {
									rawType = grp
									break
								}
							}
						}
					}
					if rawType == "" {
						rawType = "note"
					}
					gfmType := mapCalloutTypeToGFMFullDocGo(rawType)
					customTitle := ""
					bodyWithoutTitle := reCalloutTitleElemFullDocGo.ReplaceAllStringFunc(inner, func(tm string) string {
						sub := reCalloutTitleElemFullDocGo.FindStringSubmatch(tm)
						if len(sub) >= 3 {
							cand := cleanInlineHTMLFullDocGo(sub[2])
							if cand != "" && !strings.EqualFold(cand, rawType) && !strings.EqualFold(cand, gfmType) {
								customTitle = cand
							}
						}
						return ""
					})
					withCode := bodyWithoutTitle
					if stashInline != nil && strings.Contains(asciiLowerExtractString(withCode), "<code") {
						withCode = replacePairedHTMLElementsLinearFullDocGo(withCode, []string{"code"}, func(_, _, _, cInner string) string {
							return stashInline(formatInlineCodeSpanGo(cleanInlineHTMLFullDocGo(cInner)))
						}, 12000, 4000)
					}
					bodyText := cleanInlineHTMLFullDocGo(withCode)
					if bodyText != "" {
						titleSuffix := ""
						if customTitle != "" {
							titleSuffix = " " + customTitle
						}
						chunks = append(chunks, "\n\n> [!"+gfmType+"]"+titleSuffix+"\n> "+bodyText+"\n\n")
						lastIdx = tag.end
						return true
					}
				}
				chunks = append(chunks, rawHTML[lastIdx:tag.end])
				lastIdx = tag.end
			}
		} else if !tag.isSelfClosing {
			depth++
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)

	if len(chunks) == 0 {
		return rawHTML
	}
	if lastIdx < len(rawHTML) {
		chunks = append(chunks, rawHTML[lastIdx:])
	}
	return strings.Join(chunks, "")
}

func propagateSphinxPreLangLinearFullDocGo(out string) string {
	if !strings.Contains(out, "highlight-") || indexFoldASCIIExtract(out, "<pre") < 0 {
		return out
	}
	var chunks []string
	cursor := 0
	searchFrom := 0
	for searchFrom < len(out) {
		relPre := indexFoldASCIIExtract(out[searchFrom:], "<pre")
		if relPre < 0 {
			break
		}
		preIdx := searchFrom + relPre
		preEnd := preIdx + 4
		if preEnd >= len(out) || !isTagNameBoundaryByteFullDocGo(out[preEnd]) {
			searchFrom = preIdx + 4
			continue
		}
		winStart := preIdx - 760
		if winStart < cursor {
			winStart = cursor
		}
		winBefore := out[winStart:preIdx]
		if !strings.Contains(winBefore, "highlight-") || indexFoldASCIIExtract(winBefore, "<div") < 0 {
			searchFrom = preEnd
			continue
		}
		winEnd := preEnd + 1
		if winEnd > len(out) {
			winEnd = len(out)
		}
		window := out[winStart:winEnd]
		loc := reSphinxPreFullDocGo.FindStringSubmatchIndex(window)
		if loc == nil {
			searchFrom = preEnd
			continue
		}
		sub1 := window[loc[2]:loc[3]]
		sub2 := window[loc[4]:loc[5]]
		if !hasClassTokenFullDocGo(sub2, "highlight") {
			searchFrom = preEnd
			continue
		}
		lm := reSphinxOuterLangFullDocGo.FindStringSubmatch(sub1)
		if len(lm) < 2 || strings.HasPrefix(strings.ToLower(lm[1]), "source-") {
			searchFrom = preEnd
			continue
		}
		norm := normalizeFenceLangFullDocGo(lm[1])
		if norm == "" {
			searchFrom = preEnd
			continue
		}
		absStart := winStart + loc[0]
		absEnd := winStart + loc[1]
		chunks = append(chunks, out[cursor:absStart])
		chunks = append(chunks, "<div"+sub1+"><div"+sub2+`><pre data-wrapper-lang="`+norm+`"`)
		cursor = absEnd
		searchFrom = absEnd
	}
	if len(chunks) == 0 {
		return out
	}
	chunks = append(chunks, out[cursor:])
	return strings.Join(chunks, "")
}

func propagateVitePressPreLangLinearFullDocGo(out string) string {
	if indexFoldASCIIExtract(out, "<pre") < 0 {
		return out
	}
	nextLang := indexFoldASCIIExtract(out, "language-")
	nextShort := indexFoldASCIIExtract(out, "lang-")
	nextHS := indexFoldASCIIExtract(out, "highlight-source-")
	if nextLang < 0 && nextShort < 0 && nextHS < 0 {
		return out
	}
	var chunks []string
	cursor := 0
	searchFrom := 0
	for {
		if nextLang >= 0 && nextLang < searchFrom {
			if rel := indexFoldASCIIExtract(out[searchFrom:], "language-"); rel >= 0 {
				nextLang = searchFrom + rel
			} else {
				nextLang = -1
			}
		}
		if nextShort >= 0 && nextShort < searchFrom {
			if rel := indexFoldASCIIExtract(out[searchFrom:], "lang-"); rel >= 0 {
				nextShort = searchFrom + rel
			} else {
				nextShort = -1
			}
		}
		if nextHS >= 0 && nextHS < searchFrom {
			if rel := indexFoldASCIIExtract(out[searchFrom:], "highlight-source-"); rel >= 0 {
				nextHS = searchFrom + rel
			} else {
				nextHS = -1
			}
		}
		cand := nextLang
		if nextShort >= 0 && (cand < 0 || nextShort < cand) {
			cand = nextShort
		}
		if nextHS >= 0 && (cand < 0 || nextHS < cand) {
			cand = nextHS
		}
		if cand < 0 {
			break
		}
		winStart := cand - 505
		if winStart < cursor {
			winStart = cursor
		}
		ltRel := strings.LastIndexByte(out[winStart:cand], '<')
		if ltRel < 0 {
			searchFrom = cand + 5
			continue
		}
		divPos := winStart + ltRel
		if divPos+4 >= cand || !strings.EqualFold(out[divPos:divPos+4], "<div") ||
			!isTagNameBoundaryByteFullDocGo(out[divPos+4]) ||
			strings.IndexByte(out[divPos+4:cand], '>') >= 0 {
			searchFrom = cand + 5
			continue
		}
		winEnd := divPos + 1200
		if winEnd > len(out) {
			winEnd = len(out)
		}
		window := out[divPos:winEnd]
		if indexFoldASCIIExtract(window, "<pre") < 0 {
			searchFrom = cand + 5
			continue
		}
		loc := reVitePressPreFullDocGo.FindStringSubmatchIndex(window)
		if loc == nil || loc[0] != 0 {
			searchFrom = cand + 5
			continue
		}
		sub1 := window[loc[2]:loc[3]]
		sub2 := window[loc[4]:loc[5]]
		lm := reVitePressLangFullDocGo.FindStringSubmatch(sub1)
		if len(lm) < 2 {
			searchFrom = cand + 5
			continue
		}
		cleanedMid := reShortBtnFullDocGo.ReplaceAllString(sub2, "")
		cleanedMid = reShortLangSpanFullDocGo.ReplaceAllString(cleanedMid, "")
		absEnd := divPos + loc[1]
		chunks = append(chunks, out[cursor:divPos])
		chunks = append(chunks, "<div"+sub1+">"+cleanedMid+`<pre data-wrapper-lang="`+lm[1]+`"`)
		cursor = absEnd
		searchFrom = absEnd
	}
	if len(chunks) == 0 {
		return out
	}
	chunks = append(chunks, out[cursor:])
	return strings.Join(chunks, "")
}

func pruneHighLinkDensityBlocksFullDocGo(rawHTML string) string {
	if !hasAnyExactOpenTagFoldASCIIFullDocGo(rawHTML, []string{"a"}) ||
		!hasAnyExactOpenTagFoldASCIIFullDocGo(rawHTML, []string{"div", "section", "ul"}) {
		return rawHTML
	}
	candidate := replacePairedHTMLElementsLinearFullDocGo(rawHTML, []string{"div", "section", "ul"}, func(full, tag, attrStr, inner string) string {
		if !hasAnyExactOpenTagFoldASCIIFullDocGo(inner, []string{"a"}) {
			return full
		}
		if hasAnyExactOpenTagFoldASCIIFullDocGo(inner, []string{"pre", "code", "table", "h1", "article", "figure", "math", tag}) {
			return full
		}
		type aPair struct{ attrs, inner string }
		var anchors []aPair
		replacePairedHTMLElementsLinearFullDocGo(inner, []string{"a"}, func(_, _, aAttrs, aInner string) string {
			anchors = append(anchors, aPair{aAttrs, aInner})
			return ""
		}, 12000, 4000)
		if len(anchors) < 5 {
			return full
		}
		totalText := cleanInlineHTMLFullDocGo(inner)
		words := countTextWordsFullDocGo(totalText)
		if words == 0 || words >= 95 {
			return full
		}
		anchorTextLen := 0
		hashOnly := 0
		for _, am := range anchors {
			aAttrs := parseTagAttrsFullDocGo(am.attrs)
			if strings.HasPrefix(strings.TrimSpace(aAttrs["href"]), "#") {
				hashOnly++
			}
			anchorTextLen += len(cleanInlineHTMLFullDocGo(am.inner))
		}
		denom := len(totalText)
		if denom < 1 {
			denom = 1
		}
		if float64(anchorTextLen)/float64(denom) < 0.8 {
			return full
		}
		isSamePageToc := hashOnly >= 4 && hashOnly == len(anchors)
		attrs := parseTagAttrsFullDocGo(attrStr)
		hasClutter := reClutterAttrFullDocGo.MatchString(attrs["class"] + " " + attrs["id"])
		if isSamePageToc || (hasClutter && tag != "article") {
			return ""
		}
		return full
	}, maxHTMLScanCharsFullDocGo, 12000)

	if candidate == rawHTML {
		return rawHTML
	}
	beforeWords := countTextWordsFullDocGo(stripHTMLTagsQuoteAwareLinearFullDocGo(rawHTML, " ", maxHTMLScanCharsFullDocGo))
	if beforeWords < 140 {
		return rawHTML
	}
	afterWords := countTextWordsFullDocGo(stripHTMLTagsQuoteAwareLinearFullDocGo(candidate, " ", maxHTMLScanCharsFullDocGo))
	if float64(afterWords) >= float64(beforeWords)*0.55 {
		return candidate
	}
	return rawHTML
}

func cleanGitHubIssueOrPRMarkdownFullDocGo(md string) string {
	out := reGitHubDupH2FullDocGo.ReplaceAllString(md, "$1")
	low := asciiLowerExtractString(out)
	if idx := strings.Index(low, "[sign up for free](https://github.com/join"); idx >= 0 {
		out = out[:idx]
	}
	low2 := asciiLowerExtractString(out)
	if idx := strings.Index(low2, "\n### reviewers"); idx >= 0 {
		out = out[:idx]
	}
	return strings.TrimSpace(out)
}

func cleanArxivAbstractMarkdownFullDocGo(md string) string {
	out := reArxivBreadcrumbFullDocGo.ReplaceAllString(md, "")
	out = reArxivTitlePrefixFullDocGo.ReplaceAllString(out, "# ")
	out = reArxivFooterFullDocGo.ReplaceAllString(out, "")
	return strings.TrimSpace(out)
}

func extractBalancedDivAtFullDocGo(src string, openStart int) (string, bool) {
	depth := 0
	innerStart := -1
	var inner string
	found := false
	scanHTMLTagsLinearFullDocGo(src[openStart:], func(tag scannedTagFullDocGo) bool {
		if tag.tagNameLower != "div" {
			return true
		}
		if !tag.isClosing && !tag.isSelfClosing {
			depth++
			if depth == 1 {
				innerStart = tag.end
			}
			return true
		}
		if tag.isClosing && depth > 0 {
			depth--
			if depth == 0 {
				inner = src[openStart+innerStart : openStart+tag.index]
				found = true
				return false
			}
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)
	return inner, found
}

func extractStackExchangeHTMLFullDocGo(rawHTML, baseURL string, includeImages bool) (title, md string, ok bool) {
	cleanHTML := stripHTMLTagsLinearFullDocGo(rawHTML, []string{"script", "style", "noscript", "svg"}, "", maxHTMLScanCharsFullDocGo)
	qHeaderIdx := -1
	qOpenIdx := -1
	qOpenAttrs := ""
	type ansOpen struct {
		idx   int
		attrs string
	}
	var ansOpens []ansOpen

	scanHTMLTagsLinearFullDocGo(cleanHTML, func(tag scannedTagFullDocGo) bool {
		if tag.isClosing || tag.isSelfClosing || tag.tagNameLower != "div" {
			return true
		}
		attrs := parseTagAttrsFullDocGo(tag.attrs)
		id := strings.TrimSpace(attrs["id"])
		lowID := strings.ToLower(id)
		if lowID == "question-header" && qHeaderIdx < 0 {
			qHeaderIdx = tag.index
		} else if lowID == "question" && qOpenIdx < 0 {
			qOpenIdx = tag.index
			qOpenAttrs = tag.attrs
		} else if strings.HasPrefix(lowID, "answer-") && len(ansOpens) < 12 {
			allDigits := len(lowID) > 7
			for i := 7; i < len(lowID); i++ {
				if lowID[i] < '0' || lowID[i] > '9' {
					allDigits = false
					break
				}
			}
			if allDigits {
				ansOpens = append(ansOpens, ansOpen{idx: tag.index, attrs: tag.attrs})
			}
		}
		return true
	}, maxHTMLScanCharsFullDocGo, false)

	if qOpenIdx < 0 {
		return "", "", false
	}
	h1Source := cleanHTML
	if qHeaderIdx >= 0 {
		if qhInner, qhOk := extractBalancedDivAtFullDocGo(cleanHTML, qHeaderIdx); qhOk {
			h1Source = qhInner
		}
	}
	rawH1 := ""
	replacePairedHTMLElementsLinearFullDocGo(h1Source, []string{"h1"}, func(_, _, _, hInner string) string {
		if rawH1 == "" {
			rawH1 = cleanInlineHTMLFullDocGo(hInner)
		}
		return ""
	}, 65536, 4096)
	rawH1 = strings.TrimSpace(strings.TrimSuffix(strings.TrimSuffix(rawH1, "[duplicate]"), "[closed]"))
	if rawH1 == "" {
		return "", "", false
	}
	qInner, qOk := extractBalancedDivAtFullDocGo(cleanHTML, qOpenIdx)
	if !qOk {
		return "", "", false
	}

	extractPostBody := func(block string) string {
		bodyIdx := -1
		scanHTMLTagsLinearFullDocGo(block, func(t scannedTagFullDocGo) bool {
			if !t.isClosing && !t.isSelfClosing && t.tagNameLower == "div" {
				if hasClassTokenFullDocGo(t.attrs, "s-prose") ||
					hasClassTokenFullDocGo(t.attrs, "js-post-body") ||
					hasClassTokenFullDocGo(t.attrs, "post-text") {
					bodyIdx = t.index
					return false
				}
			}
			return true
		}, len(block), false)
		if bodyIdx < 0 {
			return ""
		}
		inner, bOk := extractBalancedDivAtFullDocGo(block, bodyIdx)
		if !bOk || strings.TrimSpace(inner) == "" {
			return ""
		}
		sub := ExtractHTMLDocumentFull(inner, FullExtractOptions{
			BaseURL:         baseURL,
			OnlyMainContent: false,
			IncludeImages:   includeImages,
		})
		return strings.TrimSpace(sub.Markdown)
	}

	extractComments := func(block string) []string {
		var out []string
		replacePairedHTMLElementsLinearFullDocGo(block, []string{"span"}, func(_, _, attrStr, sInner string) string {
			if len(out) < 6 && hasClassTokenFullDocGo(attrStr, "comment-copy") {
				if txt := cleanInlineHTMLFullDocGo(sInner); txt != "" {
					out = append(out, "> - *Comment*: "+txt)
				}
			}
			return ""
		}, len(block), 4096)
		return out
	}

	qMd := extractPostBody(qInner)
	if qMd == "" {
		return "", "", false
	}
	qScore := strings.TrimSpace(parseTagAttrsFullDocGo(qOpenAttrs)["data-score"])
	if qScore == "" {
		if vcInner, _, vcOk := findFirstClassSubtreeLinearFullDocGo(qInner, []string{"div"}, "js-vote-count"); vcOk {
			qScore = cleanInlineHTMLFullDocGo(vcInner)
		}
	}
	var tags []string
	seenTags := make(map[string]bool)
	replacePairedHTMLElementsLinearFullDocGo(qInner, []string{"a"}, func(_, _, attrStr, aInner string) string {
		if len(tags) < 8 && hasClassTokenFullDocGo(attrStr, "post-tag") {
			if t := cleanInlineHTMLFullDocGo(aInner); t != "" && !seenTags[t] {
				seenTags[t] = true
				tags = append(tags, "`"+t+"`")
			}
		}
		return ""
	}, len(qInner), 512)

	sections := []string{"# " + rawH1}
	var qMeta []string
	if qScore != "" {
		qMeta = append(qMeta, "**Votes**: "+qScore)
	}
	if len(tags) > 0 {
		qMeta = append(qMeta, "**Tags**: "+strings.Join(tags, ", "))
	}
	if len(qMeta) > 0 {
		sections = append(sections, strings.Join(qMeta, " · "))
	}
	sections = append(sections, "## Question\n\n"+qMd)
	if qComs := extractComments(qInner); len(qComs) > 0 {
		sections = append(sections, strings.Join(qComs, "\n"))
	}

	type seAns struct {
		accepted bool
		score    int
		md       string
		comments []string
	}
	var answers []seAns
	for _, ao := range ansOpens {
		aInner, aOk := extractBalancedDivAtFullDocGo(cleanHTML, ao.idx)
		if !aOk {
			continue
		}
		headCheck := aInner
		if len(headCheck) > 2000 {
			headCheck = headCheck[:2000]
		}
		accepted := hasClassTokenFullDocGo(ao.attrs, "accepted-answer") ||
			hasClassTokenFullDocGo(ao.attrs, "js-accepted-answer") ||
			strings.Contains(asciiLowerExtractString(headCheck), "js-accepted-answer-indicator")
		scoreRaw := strings.TrimSpace(parseTagAttrsFullDocGo(ao.attrs)["data-score"])
		if scoreRaw == "" {
			if vcInner, _, vcOk := findFirstClassSubtreeLinearFullDocGo(aInner, []string{"div"}, "js-vote-count"); vcOk {
				scoreRaw = cleanInlineHTMLFullDocGo(vcInner)
			}
		}
		score, _ := strconv.Atoi(scoreRaw)
		aMd := extractPostBody(aInner)
		if aMd == "" {
			continue
		}
		answers = append(answers, seAns{accepted: accepted, score: score, md: aMd, comments: extractComments(aInner)})
	}

	sort.SliceStable(answers, func(i, j int) bool {
		if answers[i].accepted != answers[j].accepted {
			return answers[i].accepted
		}
		return answers[i].score > answers[j].score
	})
	limit := len(answers)
	if limit > 8 {
		limit = 8
	}
	for i := 0; i < limit; i++ {
		a := answers[i]
		var heading string
		if a.accepted {
			heading = "## \u2705 Accepted Answer (Score: " + strconv.Itoa(a.score) + ")"
		} else {
			heading = "## Answer " + strconv.Itoa(i+1) + " (Score: " + strconv.Itoa(a.score) + ")"
		}
		sections = append(sections, heading+"\n\n"+a.md)
		if len(a.comments) > 0 {
			sections = append(sections, strings.Join(a.comments, "\n"))
		}
	}
	return rawH1, strings.Join(sections, "\n\n"), true
}

// trimTermColon drops the colon a page writes after a definition term. The Markdown for a term adds its own.
func trimTermColon(term string) string {
	if t := strings.TrimRight(strings.TrimSuffix(term, ":"), " "); t != "" {
		return t
	}
	return term
}

func extractIETFRfcFastFullDocGo(rawHTML, docTitle, baseURL string) (string, string, []string, bool) {
	if strings.Contains(rawHTML, `class="newpage"`) || strings.Contains(rawHTML, `class='newpage'`) {
		if rfcMD, ok := extractIETFRfcFullDocGo(rawHTML, "", docTitle); ok {
			return docTitle, rfcMD, nil, true
		}
	}
	return extractXML2RFCMarkdownGo(rawHTML, baseURL, docTitle)
}

func extractIETFRfcFullDocGo(rawHTML, currentMD, docTitle string) (string, bool) {
	var preBlocks []string
	if strings.Contains(asciiLowerExtractString(rawHTML), "newpage") {
		replacePairedHTMLElementsLinearFullDocGo(rawHTML, []string{"pre"}, func(_, _, attrStr, inner string) string {
			if len(preBlocks) < 400 && hasClassTokenFullDocGo(attrStr, "newpage") {
				preBlocks = append(preBlocks, DecodeHTMLEntities(stripHTMLTagsQuoteAwareLinearFullDocGo(inner, "", 65536)))
			}
			return ""
		}, maxHTMLScanCharsFullDocGo, 65536)
	}
	sourceText := currentMD
	if len(preBlocks) > 0 {
		sourceText = strings.Join(preBlocks, "\n")
	}
	if len(strings.TrimSpace(sourceText)) < 80 {
		return "", false
	}
	norm := strings.ReplaceAll(strings.ReplaceAll(sourceText, "\r\n", "\n"), "\f", "\n")
	var cleanedLines []string
	for _, rawLine := range strings.Split(norm, "\n") {
		rTrim := strings.TrimRight(rawLine, " \t\r")
		if reRfcPageFooterFullDocGo.MatchString(rTrim) {
			continue
		}
		fullTrim := strings.TrimLeft(rTrim, " \t")
		if strings.HasPrefix(fullTrim, "RFC ") && strings.Contains(fullTrim, "  ") && reRfcRunningHeaderFullDocGo.MatchString(fullTrim) {
			continue
		}
		if rawLine == fullTrim {
			if m := reRfcSectionHeadingFullDocGo.FindStringSubmatch(fullTrim); len(m) >= 3 {
				depth := strings.Count(m[1], ".") + 2
				if depth > 4 {
					depth = 4
				}
				cleanedLines = append(cleanedLines, "\n"+strings.Repeat("#", depth)+" "+m[1]+". "+m[2]+"\n")
				continue
			}
		}
		cleanedLines = append(cleanedLines, rawLine)
	}
	md := strings.TrimSpace(collapseExcessBlankLinesGo(strings.Join(cleanedLines, "\n")))
	if docTitle != "" && !strings.HasPrefix(md, "# ") {
		md = "# " + docTitle + "\n\n" + md
	}
	return md, true
}

func stripMediaWikiInlineLinksLinearFullDocGo(ln string) string {
	if !strings.Contains(ln, "](") || strings.IndexByte(ln, ')') < 0 {
		return ln
	}
	if !strings.Contains(ln, "wikidata.org/wiki/Special:EntityPage/") &&
		!strings.Contains(ln, "action=edit") &&
		!strings.Contains(ln, "#cite_note") &&
		!strings.Contains(ln, "#cite_ref") &&
		!strings.Contains(ln, "Wikipedia:Citation_needed") &&
		!strings.Contains(ln, "Wikipedia:Please_clarify") &&
		!strings.Contains(ln, "Wikipedia:Disputed_statement") {
		return ln
	}
	var out strings.Builder
	lastEmit := 0
	searchPos := 0
	n := len(ln)
	for searchPos < n {
		rel := strings.Index(ln[searchPos:], "](")
		if rel < 0 {
			break
		}
		mid := searchPos + rel
		scanCap := mid + 2050
		if scanCap > n {
			scanCap = n
		}
		parenDepth := 1
		endParen := -1
		nextMid := -1
		for p := mid + 2; p < scanCap; p++ {
			ch := ln[p]
			if ch == ']' && p+1 < n && ln[p+1] == '(' {
				nextMid = p
				break
			}
			if ch == '(' {
				parenDepth++
			} else if ch == ')' {
				parenDepth--
				if parenDepth == 0 {
					endParen = p
					break
				}
			}
		}
		if nextMid >= 0 {
			searchPos = nextMid
			continue
		}
		if endParen < 0 {
			if scanCap >= n {
				break
			}
			searchPos = scanCap
			continue
		}
		isEscapedInnerClose := mid > lastEmit+1 && ln[mid-1] == ']' && isBackslashEscapedAt(ln, mid-1)
		isDoubleClose := !isEscapedInnerClose && mid > lastEmit && ln[mid-1] == ']'
		lblEnd := mid
		if isDoubleClose {
			lblEnd = mid - 1
		}
		minBack := lblEnd - 66
		if minBack < lastEmit {
			minBack = lastEmit
		}
		openBr := -1
		for b := lblEnd - 1; b >= minBack; b-- {
			if ln[b] == '[' && !isBackslashEscapedAt(ln, b) {
				openBr = b
				break
			}
			if ln[b] == ']' && !isBackslashEscapedAt(ln, b) {
				break
			}
		}
		if openBr >= 0 && lblEnd > openBr {
			hasDoubleOpen := isDoubleClose && openBr > lastEmit && ln[openBr-1] == '['
			if !isDoubleClose || hasDoubleOpen {
				openStart := openBr
				if hasDoubleOpen {
					openStart = openBr - 1
				}
				label := ln[openBr+1 : lblEnd]
				if isEscapedInnerClose && strings.IndexByte(label, '\\') >= 0 {
					unesc := strings.NewReplacer(`\[`, `[`, `\]`, `]`, `\\`, `\`).Replace(label)
					if len(unesc) >= 2 && unesc[0] == '[' && unesc[len(unesc)-1] == ']' {
						label = unesc[1 : len(unesc)-1]
					} else {
						label = unesc
					}
				}
				uStr := ln[mid+2 : endParen]
				lowU := asciiLowerExtractString(uStr)
				isWikidata := !hasDoubleOpen && (strings.HasPrefix(lowU, "https://www.wikidata.org/wiki/special:entitypage/") || strings.HasPrefix(lowU, "https://wikidata.org/wiki/special:entitypage/"))
				isActionEdit := strings.Contains(lowU, "?action=edit") || strings.Contains(lowU, "&action=edit")
				isCiteLink := (strings.HasPrefix(lowU, "#cite_note") || strings.HasPrefix(lowU, "#cite_ref") ||
					strings.Contains(lowU, "wikipedia:citation_needed") || strings.Contains(lowU, "wikipedia:please_clarify") ||
					strings.Contains(lowU, "wikipedia:disputed_statement")) && reMwCiteLabelFullDocGo.MatchString(label)
				if isWikidata || isActionEdit || isCiteLink {
					cutStart := openStart
					if isWikidata || isActionEdit {
						for cutStart > lastEmit && (ln[cutStart-1] == ' ' || ln[cutStart-1] == '\t') {
							cutStart--
						}
					}
					out.WriteString(ln[lastEmit:cutStart])
					lastEmit = endParen + 1
					searchPos = endParen + 1
					continue
				}
			}
		}
		searchPos = endParen + 1
	}
	if lastEmit == 0 {
		return ln
	}
	out.WriteString(ln[lastEmit:])
	return out.String()
}

func stripMediaWikiBracketMarkersLinearFullDocGo(ln string) string {
	if strings.IndexByte(ln, '[') < 0 || strings.IndexByte(ln, ']') < 0 {
		return ln
	}
	var sb strings.Builder
	sb.Grow(len(ln))
	lastEmit := 0
	i := 0
	n := len(ln)
	for i < n {
		if ln[i] != '[' {
			i++
			continue
		}
		closeRel := strings.IndexByte(ln[i+1:], ']')
		if closeRel < 0 {
			break
		}
		closeIdx := i + 1 + closeRel
		if closeIdx-i > 80 {
			i++
			continue
		}
		after := closeIdx + 1
		// Never touch Markdown links `[label](url)` or reference definitions `[id]: url`!
		if after < n && (ln[after] == '(' || ln[after] == ':') {
			i = after
			continue
		}
		inner := ln[i+1 : closeIdx]
		isBlank := isBlankASCIILineGo(inner)
		isEditOrCite := !isBlank && reMwEditOrCiteTokenFullDocGo.MatchString(inner)
		isNumCite := !isBlank && !isEditOrCite && reMwNumBracketTokenFullDocGo.MatchString(inner)
		if isBlank || isEditOrCite || isNumCite {
			cutStart := i
			if isBlank || isEditOrCite {
				for cutStart > lastEmit && (ln[cutStart-1] == ' ' || ln[cutStart-1] == '\t') {
					cutStart--
				}
			}
			sb.WriteString(ln[lastEmit:cutStart])
			lastEmit = after
			i = after
			continue
		}
		i++
	}
	if lastEmit == 0 {
		return ln
	}
	sb.WriteString(ln[lastEmit:])
	return sb.String()
}

func cleanMediaWikiMarkdownFullDocGo(rawMD string) string {
	bounded := truncateUTF8SafeFullDocGo(rawMD, maxHTMLScanCharsFullDocGo)
	lines := strings.Split(bounded, "\n")
	out := make([]string, 0, len(lines))
	inFence := false
	var fenceChar byte
	fenceLen := 0

	for i, ln := range lines {
		trimmed := strings.TrimSpace(ln)
		if fp, rest, ok := parseFenceHeaderPrefixGo(ln); ok {
			leadSp := 0
			for leadSp < len(fp) && (fp[leadSp] == ' ' || fp[leadSp] == '\t') {
				leadSp++
			}
			ticks := fp[leadSp:]
			if leadSp <= 3 && len(ticks) >= 3 {
				if !inFence {
					if !(ticks[0] == '`' && strings.IndexByte(rest, '`') >= 0) {
						inFence = true
						fenceChar = ticks[0]
						fenceLen = len(ticks)
						out = append(out, ln)
						continue
					}
				} else if ticks[0] == fenceChar && len(ticks) >= fenceLen && isBlankASCIILineGo(rest) {
					inFence = false
					fenceChar = 0
					fenceLen = 0
					out = append(out, ln)
					continue
				}
			}
		}
		if inFence {
			out = append(out, ln)
			continue
		}
		if reMwChromeFooterFullDocGo.MatchString(trimmed) {
			break
		}
		if !strings.HasPrefix(trimmed, "|") {
			if reMwDropLine1FullDocGo.MatchString(trimmed) ||
				reMwDropJumpFullDocGo.MatchString(trimmed) ||
				reMwDropWikidataFullDocGo.MatchString(trimmed) ||
				reMwDropTaglineFullDocGo.MatchString(trimmed) ||
				reMwDropLangCountFullDocGo.MatchString(trimmed) ||
				(i < 40 && reMwDropCheckedFullDocGo.MatchString(trimmed)) {
				continue
			}
		}
		if strings.IndexByte(ln, '[') >= 0 && strings.IndexByte(ln, ']') >= 0 {
			ln = stripMediaWikiInlineLinksLinearFullDocGo(ln)
			ln = stripMediaWikiBracketMarkersLinearFullDocGo(ln)
		}
		if trimmed != "" && strings.TrimSpace(ln) == "" {
			continue
		}
		out = append(out, ln)
	}
	return strings.TrimSpace(collapseExcessBlankLinesGo(strings.Join(out, "\n")))
}

// sanitizeHTMLLangAttrFullDocGo returns the `<html lang>` value only when it has a BCP 47 shape
// (`^[A-Za-z]{2,3}(-[A-Za-z0-9]{2,8})*$`, at most 35 bytes); otherwise "". Templating leaks such as
// `{lang}`, `[locale]`, or `<%= locale %>` are rejected. Linear scan, no regexp.
func sanitizeHTMLLangAttrFullDocGo(raw string) string {
	v := strings.TrimSpace(raw)
	if len(v) < 2 || len(v) > 35 {
		return ""
	}
	isAlpha := func(c byte) bool { return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') }
	isAlnum := func(c byte) bool { return isAlpha(c) || (c >= '0' && c <= '9') }
	i := 0
	for i < len(v) && isAlpha(v[i]) {
		i++
	}
	if i < 2 || i > 3 {
		return ""
	}
	for i < len(v) {
		if v[i] != '-' {
			return ""
		}
		i++
		start := i
		for i < len(v) && isAlnum(v[i]) {
			i++
		}
		if n := i - start; n < 2 || n > 8 {
			return ""
		}
	}
	return v
}

// ExtractHTMLDocumentFull extracts clean GFM Markdown, metadata, links, images, branding,
// structured JSON-LD data, and optional paginated slices from raw HTML without external DOM dependencies.
func insertSpaceBeforeAnchorLinearFullDocGo(s string) string {
	if !strings.Contains(s, "<a") {
		return s
	}
	var sb strings.Builder
	last := 0
	pos := 0
	n := len(s)
	for pos < n {
		rel := strings.Index(s[pos:], "<a")
		if rel < 0 {
			break
		}
		idx := pos + rel
		if idx > 0 && isASCIIAlnumExtract(s[idx-1]) {
			if idx+2 == n || !(isASCIIAlnumExtract(s[idx+2]) || s[idx+2] == '_') {
				if sb.Cap() == 0 {
					sb.Grow(n + 32)
				}
				sb.WriteString(s[last:idx])
				sb.WriteByte(' ')
				last = idx
			}
		}
		pos = idx + 2
	}
	if last == 0 {
		return s
	}
	sb.WriteString(s[last:])
	return sb.String()
}

func insertSpaceBetweenAdjacentCloseOpenTagFullDocGo(s, closeTagLower, openTagLower string) string {
	cLen := len(closeTagLower)
	oLen := len(openTagLower)
	if len(s) < cLen+oLen {
		return s
	}
	var sb strings.Builder
	last := 0
	pos := 0
	n := len(s)
	for pos+cLen+oLen <= n {
		rel := indexFoldASCIIExtract(s[pos:], closeTagLower)
		if rel < 0 {
			break
		}
		idx := pos + rel
		mid := idx + cLen
		if mid+oLen <= n && hasASCIIPrefixFoldExtractGo(s[mid:], openTagLower) {
			after := mid + oLen
			if after == n || !(isASCIIAlnumExtract(s[after]) || s[after] == '_') {
				if sb.Cap() == 0 {
					sb.Grow(n + 16)
				}
				sb.WriteString(s[last:mid])
				sb.WriteByte(' ')
				last = mid
			}
		}
		pos = idx + cLen
	}
	if last == 0 {
		return s
	}
	sb.WriteString(s[last:])
	return sb.String()
}

func replaceMdnLangHeadersLinearFullDocGo(md string) string {
	if !strings.Contains(md, "```") {
		return md
	}
	var sb strings.Builder
	last := 0
	pos := 0
	n := len(md)
	for pos < n {
		rel := strings.Index(md[pos:], "```")
		if rel < 0 {
			break
		}
		fenceIdx := pos + rel
		winStart := fenceIdx - 48
		if winStart < last {
			winStart = last
		}
		lineEndRel := strings.IndexByte(md[fenceIdx+3:], '\n')
		if lineEndRel >= 0 && lineEndRel <= 64 {
			winEnd := fenceIdx + 3 + lineEndRel + 1
			idx := reMdnLangHeaderFullDocGo.FindStringSubmatchIndex(md[winStart:winEnd])
			if len(idx) >= 8 && !(winStart > 0 && idx[2] == idx[3]) {
				mStart := winStart + idx[0]
				mEnd := winStart + idx[1]
				lang := strings.TrimSpace(md[winStart+idx[6] : winStart+idx[7]])
				if lang == "" {
					lang = normalizeFenceLangFullDocGo(md[winStart+idx[4] : winStart+idx[5]])
				}
				if sb.Cap() == 0 {
					sb.Grow(n)
				}
				sb.WriteString(md[last:mStart])
				sb.WriteString(md[winStart+idx[2] : winStart+idx[3]])
				sb.WriteString("```")
				sb.WriteString(lang)
				sb.WriteByte('\n')
				last = mEnd
				pos = mEnd
				continue
			}
		}
		pos = fenceIdx + 3
	}
	if last == 0 {
		return md
	}
	sb.WriteString(md[last:])
	return sb.String()
}

func hasListBlockMarkerQuickFullDocGo(seg string) bool {
	if strings.Contains(seg, "```") || strings.Contains(seg, "~~~") || strings.Contains(seg, "@@EFFENCE_") || strings.Contains(seg, "@@EFCODE_") {
		return reListBlockContentFullDocGo.MatchString(seg)
	}
	if strings.IndexByte(seg, '#') < 0 && strings.IndexByte(seg, '|') < 0 && strings.IndexByte(seg, '>') < 0 {
		return false
	}
	pos := 0
	n := len(seg)
	for pos < n {
		for pos < n && (seg[pos] == ' ' || seg[pos] == '\t') {
			pos++
		}
		if pos < n && (seg[pos] == '#' || seg[pos] == '|' || seg[pos] == '>') {
			return reListBlockContentFullDocGo.MatchString(seg)
		}
		rel := strings.IndexByte(seg[pos:], '\n')
		if rel < 0 {
			break
		}
		pos += rel + 1
	}
	return false
}

func hasPrefixFoldASCIIFullDoc(s, prefixLower string) bool {
	if len(s) < len(prefixLower) {
		return false
	}
	for i := 0; i < len(prefixLower); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c != prefixLower[i] {
			return false
		}
	}
	return true
}

func hasSuffixFoldASCIIFullDoc(s, suffixLower string) bool {
	if len(s) < len(suffixLower) {
		return false
	}
	off := len(s) - len(suffixLower)
	for i := 0; i < len(suffixLower); i++ {
		c := s[off+i]
		if c >= 'A' && c <= 'Z' {
			c += 32
		}
		if c != suffixLower[i] {
			return false
		}
	}
	return true
}

func extractPreOnlyDocumentFastFullDocGo(boundedRawHTML string) (string, bool) {
	md, _, _, ok := extractPreOnlyDocumentFastPartsFullDocGo(boundedRawHTML)
	return md, ok
}

func extractPreOnlyDocumentFastPartsFullDocGo(boundedRawHTML string) (string, string, int, bool) {
	headLim := len(boundedRawHTML)
	if headLim > 4096 {
		headLim = 4096
	}
	preIdx := indexFoldASCIIExtract(boundedRawHTML[:headLim], "<pre")
	if preIdx < 0 || preIdx+4 >= len(boundedRawHTML) {
		return "", "", 0, false
	}
	after := boundedRawHTML[preIdx+4]
	if after != '>' && !isASCIIWhitespaceByte(after) && after != '/' {
		return "", "", 0, false
	}
	prefix := boundedRawHTML[:preIdx]
	for _, dis := range []string{"<main", "<article", "<section", "<table", "<ul", "<ol", "<p", "<h1", "<h2", "<h3", "<div", "<blockquote", "<form", "<nav", "<header", "<aside", "<footer"} {
		if indexFoldASCIIExtract(prefix, dis) >= 0 {
			return "", "", 0, false
		}
	}
	preOpenEnd := -1
	var quote byte
	for cur := preIdx + 4; cur < len(boundedRawHTML); cur++ {
		ch := boundedRawHTML[cur]
		if quote != 0 {
			if ch == quote {
				quote = 0
			}
		} else if (ch == '"' || ch == '\'') && htmlquote.OpensValue(boundedRawHTML, cur) {
			quote = ch
		} else if ch == '>' {
			preOpenEnd = cur + 1
			break
		}
	}
	if preOpenEnd < 0 {
		return "", "", 0, false
	}
	preEnd := len(boundedRawHTML)
	suffixStart := len(boundedRawHTML)
	if closeRel := indexFoldASCIIExtract(boundedRawHTML[preOpenEnd:], "</pre"); closeRel >= 0 {
		closeIdx := preOpenEnd + closeRel
		if closeIdx-preOpenEnd < 64*1024 {
			return "", "", 0, false
		}
		suffix := boundedRawHTML[closeIdx:]
		for _, dis := range []string{"<main", "<article", "<section", "<table", "<ul", "<ol", "<p", "<h1", "<h2", "<h3", "<div", "<blockquote"} {
			if indexFoldASCIIExtract(suffix, dis) >= 0 {
				return "", "", 0, false
			}
		}
		preEnd = closeIdx
		suffixStart = closeIdx
	} else if preEnd-preOpenEnd < 64*1024 {
		return "", "", 0, false
	}
	inner := boundedRawHTML[preOpenEnd:preEnd]
	if strings.IndexByte(inner, '<') >= 0 && strings.IndexByte(inner, '>') >= 0 {
		inner = stripHTMLTagsQuoteAwareLinearFullDocGo(inner, "", maxHTMLScanCharsFullDocGo)
	}
	if strings.IndexByte(inner, '&') >= 0 {
		inner = decodeMarkdownProseEntitiesPreservingLinksAndLtGo(inner)
	}
	// Single-pass linear whitespace normalization (trim per-line horizontal space, collapse blank lines <= 1)
	var sb strings.Builder
	sb.Grow(len(inner))
	n := len(inner)
	pos := 0
	blankRun := 0
	emittedAny := false
	for pos < n {
		nlRel := strings.IndexByte(inner[pos:], '\n')
		lineEnd := n
		if nlRel >= 0 {
			lineEnd = pos + nlRel
		}
		line := inner[pos:lineEnd]
		if len(line) > 0 && line[len(line)-1] == '\r' {
			line = line[:len(line)-1]
		}
		// Trim leading/trailing spaces & tabs
		s := 0
		e := len(line)
		for s < e && (line[s] == ' ' || line[s] == '\t') {
			s++
		}
		for e > s && (line[e-1] == ' ' || line[e-1] == '\t') {
			e--
		}
		if s >= e {
			if emittedAny {
				blankRun++
			}
		} else {
			if emittedAny {
				if blankRun > 0 {
					sb.WriteString("\n\n")
				} else {
					sb.WriteByte('\n')
				}
			}
			blankRun = 0
			emittedAny = true
			// Collapse internal runs of >= 2 spaces/tabs to single space using slice writes
			seg := line[s:e]
			if strings.Contains(seg, "  ") || strings.IndexByte(seg, '\t') >= 0 {
				runStart := 0
				for i := 0; i < len(seg); {
					ch := seg[i]
					if ch == ' ' || ch == '\t' {
						j := i + 1
						for j < len(seg) && (seg[j] == ' ' || seg[j] == '\t') {
							j++
						}
						if ch == '\t' || j-i > 1 {
							if i > runStart {
								sb.WriteString(seg[runStart:i])
							}
							sb.WriteByte(' ')
							runStart = j
						}
						i = j
					} else {
						i++
					}
				}
				if runStart < len(seg) {
					sb.WriteString(seg[runStart:])
				}
			} else {
				sb.WriteString(seg)
			}
		}
		if nlRel < 0 {
			break
		}
		pos = lineEnd + 1
	}
	out := sb.String()
	if out == "" {
		return "", "", 0, false
	}
	return out, prefix, suffixStart, true
}

// replaceSentinelPrefixFullDocGo puts each entry of stash in the place of its first placeholder and empties it. Further
// placeholders of the same entry are removed: a page can hide them in character references, and one long entry written
// many times would fill the memory.
func replaceSentinelPrefixFullDocGo(s, prefix, suffix string, stash []string) string {
	if !strings.Contains(s, prefix) {
		return s
	}
	var sb strings.Builder
	sb.Grow(len(s))
	pos := 0
	n := len(s)
	pLen := len(prefix)
	sLen := len(suffix)
	for pos < n {
		rel := strings.Index(s[pos:], prefix)
		if rel < 0 {
			break
		}
		hit := pos + rel
		numStart := hit + pLen
		p := numStart
		for p < n && s[p] >= '0' && s[p] <= '9' {
			p++
		}
		if p > numStart && p+sLen <= n && s[p:p+sLen] == suffix {
			idx, err := strconv.Atoi(s[numStart:p])
			sb.WriteString(s[pos:hit])
			if err == nil && idx >= 0 && idx < len(stash) {
				sb.WriteString(stash[idx])
				stash[idx] = ""
			}
			pos = p + sLen
			continue
		}
		sb.WriteString(s[pos:numStart])
		pos = numStart
	}
	if pos == 0 {
		return s
	}
	sb.WriteString(s[pos:])
	return sb.String()
}

func firstNonEmptyFullDocGo(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func stripMarkdownImagesLinearFullDocGo(prose string) string {
	if !strings.Contains(prose, "![") {
		return prose
	}
	lines := strings.Split(prose, "\n")
	changed := false
	for li, line := range lines {
		if !strings.Contains(line, "![") {
			continue
		}
		cursors := newMdLineCursorsGo()
		var out strings.Builder
		lastIdx := 0
		i := 0
		for i < len(line) {
			ch := line[i]
			if ch == '`' && !isBackslashEscapedAt(line, i) {
				tEnd, sEnd := scanCodeSpanEndLinearGo(line, i, cursors)
				if sEnd > 0 {
					i = sEnd
				} else {
					i = tEnd
				}
				continue
			}
			if ch == '!' && !isBackslashEscapedAt(line, i) {
				if tok := tryParseMarkdownLinkOrImageAtGo(line, i, cursors, false); tok != nil && tok.isImage {
					out.WriteString(line[lastIdx:i])
					i = tok.end
					lastIdx = i
					changed = true
					continue
				}
			}
			i++
		}
		if lastIdx > 0 {
			out.WriteString(line[lastIdx:])
			lines[li] = out.String()
		}
	}
	if !changed {
		return prose
	}
	return strings.Join(lines, "\n")
}

func dehyphenatePDFProseFullDocGo(part string) string {
	if !strings.Contains(part, "-\n") && !strings.Contains(part, "-\r\n") {
		return part
	}
	var sb strings.Builder
	sb.Grow(len(part))
	lastCopy := 0
	i := 0
	n := len(part)
	for i < n {
		if part[i] != '-' {
			i++
			continue
		}
		nlStart := i + 1
		nlEnd := -1
		if nlStart < n && part[nlStart] == '\n' {
			nlEnd = nlStart + 1
		} else if nlStart+1 < n && part[nlStart] == '\r' && part[nlStart+1] == '\n' {
			nlEnd = nlStart + 2
		}
		if nlEnd < 0 {
			i++
			continue
		}
		// Walk backward 1..64 ASCII alnum chars and verify preceding byte is NOT ASCII alnum.
		lStart := i
		for lStart > lastCopy && i-lStart < 64 && isASCIIAlnumExtract(part[lStart-1]) {
			lStart--
		}
		leftLen := i - lStart
		if leftLen < 1 || (lStart > 0 && isASCIIAlnumExtract(part[lStart-1])) {
			i = nlEnd
			continue
		}
		rStart := nlEnd
		for rStart < n && rStart-nlEnd < 32 && (part[rStart] == ' ' || part[rStart] == '\t') {
			rStart++
		}
		rEnd := rStart
		for rEnd < n && rEnd-rStart < 64 && isASCIIAlphaExtract(part[rEnd]) {
			rEnd++
		}
		if rEnd == rStart {
			i = nlEnd
			continue
		}
		left := part[lStart:i]
		right := part[rStart:rEnd]
		keepHyphen := (left[len(left)-1] >= '0' && left[len(left)-1] <= '9') ||
			(right[0] >= 'A' && right[0] <= 'Z') ||
			pdfCompoundPrefixesFullDocGo[strings.ToLower(left)]
		sb.WriteString(part[lastCopy:lStart])
		if keepHyphen {
			sb.WriteString(left + "-" + right)
		} else {
			sb.WriteString(left + right)
		}
		lastCopy = rEnd
		i = rEnd
	}
	if lastCopy == 0 {
		return part
	}
	sb.WriteString(part[lastCopy:])
	return sb.String()
}

// CleanPDFMarkdown normalizes Poppler / OCR PDF layout whitespace (column-alignment spaces and line-wrap hyphenations)
// while leaving fenced code blocks untouched.
func CleanPDFMarkdown(md string) string {
	if md == "" {
		return md
	}
	bounded := truncateUTF8SafeFullDocGo(md, maxHTMLScanCharsFullDocGo)
	parts := SplitMarkdownByCodeFences(bounded)
	for idx, part := range parts {
		if idx%2 == 1 {
			continue
		}
		dehyph := dehyphenatePDFProseFullDocGo(part)
		lines := strings.Split(dehyph, "\n")
		for li, line := range lines {
			trimmedStart := strings.TrimLeft(line, " \t")
			if strings.HasPrefix(trimmedStart, "|") {
				lines[li] = strings.TrimRight(line, " \t\r")
			} else {
				lines[li] = reSpaceRun.ReplaceAllString(strings.TrimSpace(line), " ")
			}
		}
		parts[idx] = collapseExcessBlankLinesGo(strings.Join(lines, "\n"))
	}
	return strings.TrimSpace(strings.Join(parts, ""))
}

// ExtractPDFTitle derives a clean document title from extracted PDF Markdown, skipping copyright/conference boilerplate
// and falling back to the URL filename when needed.
func ExtractPDFTitle(md, urlStr string) string {
	head := strings.ReplaceAll(truncateUTF8SafeFullDocGo(md, 2400), "\r\n", "\n")
	var paragraphs []string
	for _, rawP := range strings.Split(head, "\n\n") {
		p := strings.TrimSpace(rawP)
		if p != "" {
			paragraphs = append(paragraphs, p)
			if len(paragraphs) >= 6 {
				break
			}
		}
	}
	var candidateParagraphs []string
	for _, p := range paragraphs {
		if !rePDFBoilerplateFullDocGo.MatchString(p) {
			candidateParagraphs = append(candidateParagraphs, p)
		}
	}
	scanSource := candidateParagraphs
	if len(scanSource) == 0 {
		scanSource = paragraphs
	}
	var scanLines []string
	for _, p := range scanSource {
		scanLines = append(scanLines, strings.Split(p, "\n")...)
	}
	limit := len(scanLines)
	if limit > 14 {
		limit = 14
	}
	for _, rawLine := range scanLines[:limit] {
		line := strings.TrimLeft(rawLine, "#")
		line = strings.Join(strings.Fields(line), " ")
		if len(line) < 3 || len(line) > 120 {
			continue
		}
		if rePDFSkipTitleLineFullDocGo.MatchString(line) {
			continue
		}
		hasLower := false
		for i := 0; i < len(line); i++ {
			if line[i] >= 'a' && line[i] <= 'z' {
				hasLower = true
				break
			}
		}
		if !hasLower && rePDFAllCapsLineFullDocGo.MatchString(line) {
			words := strings.Fields(strings.ToLower(line))
			for wi, w := range words {
				if len(w) > 0 && w[0] >= 'a' && w[0] <= 'z' {
					words[wi] = strings.ToUpper(w[:1]) + w[1:]
				}
			}
			return strings.Join(words, " ")
		}
		return line
	}
	if urlStr != "" {
		if u, err := url.Parse(urlStr); err == nil {
			segs := strings.Split(strings.Trim(u.Path, "/"), "/")
			if len(segs) > 0 && segs[len(segs)-1] != "" {
				lastSeg := segs[len(segs)-1]
				if dec, err := url.PathUnescape(lastSeg); err == nil {
					lastSeg = dec
				}
				if strings.HasSuffix(strings.ToLower(lastSeg), ".pdf") {
					lastSeg = lastSeg[:len(lastSeg)-4]
				}
				cleaned := strings.NewReplacer("-", " ", "_", " ").Replace(lastSeg)
				cleaned = strings.Join(strings.Fields(cleaned), " ")
				if cleaned != "" {
					return cleaned
				}
			}
		}
	}
	return ""
}

func sanitizeFrontmatterFieldTextFullDocGo(raw string) string {
	s := raw
	if strings.Contains(s, "<!--") {
		s = stripHTMLCommentsLinearFullDocGo(s, 4096)
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripHTMLTagsLinearFullDocGo(s, []string{"script", "style", "iframe", "svg", "noscript", "template"}, " ", 4096)
	}
	if strings.IndexByte(s, '<') >= 0 {
		s = stripHTMLTagsQuoteAwareLinearFullDocGo(s, " ", 4096)
	}
	decoded := strings.Join(strings.Fields(stripInvisibleSmugglingCharsGo(decodeMarkdownEntitiesEscapingLinkBracketsPreservingLtGo(s))), " ")
	return SanitizeScrapedMetadataField(decoded, 2000)
}

// ParseMarkdownFrontmatter parses and strips a leading YAML `---` frontmatter block (up to 4 KiB),
// returning sanitized `title`, `description`, and remaining `body`.
func ParseMarkdownFrontmatter(md string) (title, description, body string) {
	if !strings.HasPrefix(md, "---") {
		return "", "", md
	}
	headRaw := truncateUTF8SafeFullDocGo(md, 4300)
	head := strings.ReplaceAll(headRaw, "\r\n", "\n")
	if !strings.HasPrefix(head, "---\n") {
		return "", "", md
	}
	closeRel := strings.Index(head[4:], "\n---")
	if closeRel < 0 {
		return "", "", md
	}
	closeIdx := 4 + closeRel
	if closeIdx > 4004 {
		return "", "", md
	}
	afterClose := closeIdx + 4
	if afterClose < len(head) && head[afterClose] != '\n' {
		return "", "", md
	}

	fmBlock := head[4:closeIdx]
	hasYamlKV := false
	for _, line := range strings.Split(fmBlock, "\n") {
		trimmedLine := strings.TrimSpace(line)
		if trimmedLine == "" || strings.HasPrefix(trimmedLine, "#") {
			continue
		}
		colonIdx := strings.IndexByte(trimmedLine, ':')
		if colonIdx <= 0 || colonIdx > 64 {
			continue
		}
		rawKey := strings.TrimRight(trimmedLine[:colonIdx], " \t")
		if rawKey == "" {
			continue
		}
		validKey := true
		for i := 0; i < len(rawKey); i++ {
			c := rawKey[i]
			if !(isASCIIAlnumExtract(c) || c == '_' || c == '-') {
				validKey = false
				break
			}
		}
		if !validKey {
			continue
		}
		hasYamlKV = true
		k := strings.ToLower(rawKey)
		v := strings.TrimSpace(trimmedLine[colonIdx+1:])
		if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
			v = strings.TrimSpace(v[1 : len(v)-1])
		}
		if k == "title" && v != "" && title == "" {
			title = sanitizeFrontmatterFieldTextFullDocGo(v)
		} else if k == "description" && v != "" && description == "" {
			description = sanitizeFrontmatterFieldTextFullDocGo(v)
		}
	}
	if !hasYamlKV {
		return "", "", md
	}

	// Advance past matching `---` + following blank lines in original `md` (supporting both `\n` and `\r\n`).
	pos := 3
	if pos < len(md) && md[pos] == '\r' {
		pos++
	}
	if pos < len(md) && md[pos] == '\n' {
		pos++
	}
	for pos < len(md) {
		nlRel := strings.IndexByte(md[pos:], '\n')
		var lineEnd, nextLine int
		if nlRel < 0 {
			lineEnd = len(md)
			nextLine = len(md)
		} else {
			lineEnd = pos + nlRel
			nextLine = lineEnd + 1
		}
		lineContent := strings.TrimSuffix(md[pos:lineEnd], "\r")
		if lineContent == "---" {
			pos = nextLine
			for pos < len(md) {
				if md[pos] == '\n' {
					pos++
				} else if pos+1 < len(md) && md[pos] == '\r' && md[pos+1] == '\n' {
					pos += 2
				} else {
					break
				}
			}
			return title, description, md[pos:]
		}
		pos = nextLine
	}
	return title, description, md
}

// ExtractMarkdownLinksAndImages scans non-fenced Markdown prose in O(N) time and returns resolved
// HTTP/HTTPS links (up to 250) and non-decorative images (up to 60).
func ExtractMarkdownLinksAndImages(md, baseURL string) (links []string, images []ImageInfo) {
	bounded := truncateUTF8SafeFullDocGo(md, maxHTMLScanCharsFullDocGo)
	_, _, fmBody := ParseMarkdownFrontmatter(bounded)
	parts := SplitMarkdownByCodeFences(fmBody)
	var proseSegs []string
	for idx, p := range parts {
		if idx%2 == 0 {
			proseSegs = append(proseSegs, p)
		}
	}
	proseOnly := strings.Join(proseSegs, "\n")

	links = make([]string, 0)
	seenLinks := make(map[string]bool)
	images = make([]ImageInfo, 0)
	seenImages := make(map[string]bool)

	var collectFromLine func(line string)
	collectFromLine = func(line string) {
		if !strings.Contains(line, "](") && strings.IndexByte(line, '<') < 0 {
			return
		}
		cursors := newMdLineCursorsGo()
		nextGt := -1
		noGtLeft := false
		i := 0
		for i < len(line) {
			if len(links) >= 250 && len(images) >= 60 {
				break
			}
			ch := line[i]
			if ch == '`' {
				if isBackslashEscapedAt(line, i) {
					i++
					continue
				}
				tEnd, sEnd := scanCodeSpanEndLinearGo(line, i, cursors)
				if sEnd > 0 {
					i = sEnd
				} else {
					i = tEnd
				}
				continue
			}
			if ch == '<' && !noGtLeft && len(links) < 250 {
				if nextGt <= i {
					rel := strings.IndexByte(line[i+1:], '>')
					if rel < 0 {
						noGtLeft = true
					} else {
						nextGt = i + 1 + rel
					}
				}
				if !noGtLeft && nextGt > i+8 && nextGt-i <= 2048 {
					autoCand := line[i+1 : nextGt]
					if isValidHttpAutolinkGo(autoCand) {
						if resolved := resolveHTTPSHrefFullDocGo(autoCand, baseURL, false); resolved != "" && !seenLinks[resolved] {
							seenLinks[resolved] = true
							links = append(links, resolved)
						}
						i = nextGt + 1
						continue
					}
				}
			}
			if (ch == '!' || ch == '[') && !isBackslashEscapedAt(line, i) {
				if tok := tryParseMarkdownLinkOrImageAtGo(line, i, cursors, true); tok != nil {
					rawHref := strings.TrimSpace(tok.rawURL)
					if tok.isImage {
						if len(images) < 60 && rawHref != "" && !isDisallowedMarkdownLinkDestinationGo(rawHref) {
							alt := strings.TrimSpace(tok.rawLabel)
							if resolved := resolveHTTPSHrefFullDocGo(rawHref, baseURL, false); resolved != "" && !seenImages[resolved] && !isTinyOrAvatarImageURLFullDocGo(resolved, alt) {
								seenImages[resolved] = true
								images = append(images, ImageInfo{URL: resolved, Alt: alt})
							}
						}
					} else {
						if strings.Contains(tok.rawLabel, "![") && len(images) < 60 {
							collectFromLine(tok.rawLabel)
						}
						if len(links) < 250 && rawHref != "" && !strings.HasPrefix(rawHref, "#") && !isDisallowedMarkdownLinkDestinationGo(rawHref) {
							if resolved := resolveHTTPSHrefFullDocGo(rawHref, baseURL, false); resolved != "" && !seenLinks[resolved] {
								seenLinks[resolved] = true
								links = append(links, resolved)
							}
						}
					}
					i = tok.end
					continue
				}
			}
			i++
		}
	}

	for _, rawLine := range strings.Split(strings.ReplaceAll(proseOnly, "\r\n", "\n"), "\n") {
		if len(links) >= 250 && len(images) >= 60 {
			break
		}
		collectFromLine(rawLine)
	}
	return links, images
}

// ExtractMarkdownLinksImagesAndMeta extracts resolved links, optional images, and frontmatter/H1 title + description.
func ExtractMarkdownLinksImagesAndMeta(md, baseURL string, includeImages bool) (links []string, images []ImageInfo, title, description string) {
	bounded := truncateUTF8SafeFullDocGo(md, maxHTMLScanCharsFullDocGo)
	fmTitle, fmDesc, fmBody := ParseMarkdownFrontmatter(bounded)
	title = fmTitle
	description = fmDesc
	links, images = ExtractMarkdownLinksAndImages(bounded, baseURL)
	if !includeImages {
		images = []ImageInfo{}
	}
	if title == "" {
		proseSegs := SplitMarkdownByCodeFences(fmBody)
		for idx, seg := range proseSegs {
			if idx%2 != 0 {
				continue
			}
			for _, rawLine := range strings.Split(strings.ReplaceAll(seg, "\r\n", "\n"), "\n") {
				trimmed := strings.TrimSpace(rawLine)
				if trimmed == "" || strings.HasPrefix(trimmed, ">") {
					continue
				}
				if strings.HasPrefix(trimmed, "# ") || strings.HasPrefix(trimmed, "#\t") {
					h1Raw := strings.TrimSpace(trimmed[1:])
					cleanH1 := sanitizeFrontmatterFieldTextFullDocGo(stripMarkdownLinksToLabelsLinearFmtGo(h1Raw))
					if cleanH1 != "" {
						title = cleanH1
						break
					}
				}
			}
			if title != "" {
				break
			}
		}
	}
	return links, images, title, description
}

// CollapseAnimatedCounterTickers dedupes animated slot/ticker counter clones
// (`"382,831,172 3 8 2, 8 3 1, 1 7 2"` -> `"382,831,172"`) in linear O(N) time.
func CollapseAnimatedCounterTickers(prose string) string {
	hasComma := strings.IndexByte(prose, ',') >= 0
	if !hasComma {
		run := 0
		has4Digits := false
		for i := 0; i < len(prose); i++ {
			if prose[i] >= '0' && prose[i] <= '9' {
				run++
				if run >= 4 {
					has4Digits = true
					break
				}
			} else {
				run = 0
			}
		}
		if !has4Digits {
			return prose
		}
	}

	var out strings.Builder
	lastCopy := 0
	i := 0
	n := len(prose)

	stepTickerWS := func(idx int) (int, bool) {
		if idx >= n {
			return 0, false
		}
		if prose[idx] == ' ' || prose[idx] == '\t' {
			return 1, true
		}
		if idx+1 < n && prose[idx] == 0xC2 && prose[idx+1] == 0xA0 { // UTF-8 NBSP (\u00a0)
			return 2, true
		}
		return 0, false
	}

	for i < n {
		c := prose[i]
		var prev byte
		if i > 0 {
			prev = prose[i-1]
		}
		if c >= '0' && c <= '9' && !((prev >= '0' && prev <= '9') || prev == ',') {
			j := i
			var digits strings.Builder
			commas := 0
			for j < n {
				ch := prose[j]
				if ch >= '0' && ch <= '9' {
					digits.WriteByte(ch)
					j++
				} else if ch == ',' && j > i && j+1 < n && prose[j+1] >= '0' && prose[j+1] <= '9' {
					commas++
					j++
				} else {
					break
				}
			}
			dStr := digits.String()
			if (commas >= 1 || len(dStr) >= 4) && len(dStr) >= 4 && j < n {
				keepEnd := j
				for keepEnd < n && (prose[keepEnd] == '*' || prose[keepEnd] == '_') {
					keepEnd++
				}
				k := keepEnd
				leadNL := 0
				for k < n {
					if w, ok := stepTickerWS(k); ok {
						k += w
					} else if prose[k] == '\n' && leadNL < 2 {
						leadNL++
						k++
					} else {
						break
					}
				}
				if k > keepEnd {
					var tDigits strings.Builder
					tSpaces := 0
					m := k
					lastAcceptedEnd := k
					for m < n && tDigits.Len() < len(dStr) {
						mc := prose[m]
						if mc >= '0' && mc <= '9' {
							tDigits.WriteByte(mc)
							m++
							lastAcceptedEnd = m
						} else if mc == ',' {
							m++
						} else if w, ok := stepTickerWS(m); ok {
							tSpaces++
							m += w
						} else if mc == '\n' {
							tSpaces++
							m++
						} else {
							break
						}
					}
					var nextAfter byte
					if lastAcceptedEnd < n {
						nextAfter = prose[lastAcceptedEnd]
					}
					minReqSpaces := 2
					if commas == 0 {
						minReqSpaces = len(dStr) - 1
						if minReqSpaces < 3 {
							minReqSpaces = 3
						}
					}
					if tDigits.String() == dStr && tSpaces >= minReqSpaces && !(nextAfter >= '0' && nextAfter <= '9') {
						out.WriteString(prose[lastCopy:keepEnd])
						lastCopy = lastAcceptedEnd
						i = lastAcceptedEnd
						continue
					}
				}
			}
			if j > i {
				i = j
			} else {
				i++
			}
			continue
		}
		i++
	}
	if lastCopy == 0 {
		return prose
	}
	out.WriteString(prose[lastCopy:])
	return out.String()
}

func closeUnclosedInlineCodeInFinalProseFullDocGo(lastProse string) (string, bool) {
	if strings.IndexByte(lastProse, '`') < 0 {
		return lastProse, false
	}
	// Scan only the final blank-line-delimited paragraph.
	tailStart := 0
	lines := strings.Split(lastProse, "\n")
	curOffset := 0
	for _, ln := range lines {
		if isBlankASCIILineGo(ln) {
			tailStart = curOffset + len(ln) + 1
		}
		curOffset += len(ln) + 1
	}
	if tailStart > len(lastProse) {
		tailStart = len(lastProse)
	}
	tailPara := lastProse[tailStart:]
	hasBS := strings.IndexByte(tailPara, '\\') >= 0
	p := 0
	openTickLen := 0
	for p < len(tailPara) {
		rel := strings.IndexByte(tailPara[p:], '`')
		if rel < 0 {
			break
		}
		p += rel
		if hasBS && isBackslashEscapedAt(tailPara, p) {
			p++
			continue
		}
		tEnd := p + 1
		for tEnd < len(tailPara) && tailPara[tEnd] == '`' {
			tEnd++
		}
		want := tEnd - p
		q := tEnd
		matchedEnd := -1
		for q < len(tailPara) {
			hitRel := strings.IndexByte(tailPara[q:], '`')
			if hitRel < 0 {
				break
			}
			hit := q + hitRel
			rEnd := hit + 1
			for rEnd < len(tailPara) && tailPara[rEnd] == '`' {
				rEnd++
			}
			if rEnd-hit == want {
				matchedEnd = rEnd
				break
			}
			q = rEnd
		}
		if matchedEnd < 0 {
			openTickLen = want
			break
		}
		p = matchedEnd
	}
	if openTickLen == 0 {
		return lastProse, false
	}
	trimmedRight := strings.TrimRight(lastProse, " \t\r\n")
	trailingWS := lastProse[len(trimmedRight):]
	pad := ""
	if strings.HasSuffix(trimmedRight, "`") {
		pad = " "
	}
	return trimmedRight + pad + strings.Repeat("`", openTickLen) + trailingWS, true
}

func sanitizeMarkdownPageSliceFullDocGo(fullMD string, safeOffset int, rawSlice string, allowPdfPageMarkers bool) string {
	if rawSlice == "" {
		return ""
	}
	reconstructed := rawSlice
	forceLeadingNL := false

	if safeOffset > 0 && len(fullMD) > 0 {
		clamped := safeOffset
		if clamped > len(fullMD) {
			clamped = len(fullMD)
		}
		state := mdFenceRecognizerStateGo{prevLineWasASCIIBlank: true}
		pos := 0
		for pos <= clamped && pos <= len(fullMD) {
			nlRel := strings.IndexByte(fullMD[pos:], '\n')
			lineEnd := len(fullMD)
			nextPos := len(fullMD) + 1
			if nlRel >= 0 {
				lineEnd = pos + nlRel
				nextPos = lineEnd + 1
			}
			rawLine := strings.TrimSuffix(fullMD[pos:lineEnd], "\r")
			containsOffset := clamped >= pos && clamped <= lineEnd
			if !containsOffset {
				stepCanonicalMarkdownFenceLineGo(rawLine, &state, true)
				pos = nextPos
				continue
			}
			wasInFence := state.inFence
			prevCh := state.fenceChar
			prevEff := state.effectiveFenceLen
			if state.fenceLen > prevEff {
				prevEff = state.fenceLen
			}
			stepRes := stepCanonicalMarkdownFenceLineGo(rawLine, &state, true)
			firstNL := strings.IndexByte(reconstructed, '\n')
			if stepRes.kind == fenceStepOpenTrustedGo && clamped > pos {
				forceLeadingNL = true
				eff := state.effectiveFenceLen
				if state.fenceLen > eff {
					eff = state.fenceLen
				}
				fenceStr := strings.Repeat(string(state.fenceChar), eff)
				if firstNL >= 0 {
					reconstructed = fenceStr + stepRes.openedInfo + "\n" + reconstructed[firstNL+1:]
				} else {
					reconstructed = fenceStr + "\n" + fenceStr
				}
			} else if wasInFence && stepRes.kind == fenceStepInTrustedGo {
				forceLeadingNL = true
				fenceStr := strings.Repeat(string(prevCh), prevEff)
				reconstructed = fenceStr + "\n" + reconstructed
			} else if stepRes.kind == fenceStepCloseTrustedGo {
				forceLeadingNL = true
				head := reconstructed
				tail := ""
				if firstNL >= 0 {
					head = reconstructed[:firstNL]
					tail = reconstructed[firstNL:]
				}
				var esc strings.Builder
				for i := 0; i < len(head); i++ {
					if head[i] == '`' || head[i] == '~' {
						esc.WriteByte('\\')
					}
					esc.WriteByte(head[i])
				}
				reconstructed = esc.String() + tail
			}
			break
		}
	}

	_, segs := recognizeAndHardenMarkdownFencesGo(reconstructed, true)
	if len(segs) > 0 && (len(segs)-1)%2 == 0 {
		if closedLast, changed := closeUnclosedInlineCodeInFinalProseFullDocGo(segs[len(segs)-1]); changed {
			segs[len(segs)-1] = closedLast
			_, segs = recognizeAndHardenMarkdownFencesGo(strings.Join(segs, ""), true)
		}
	}

	for idx, seg := range segs {
		if idx%2 == 1 {
			segs[idx] = cleanCodeFenceSegmentGo(seg)
			continue
		}
		p := stripInvisibleSmugglingCharsGo(seg)
		p = escapeGfmTaskListCheckboxesLinearGo(p)
		p = neutralizeAllUnsafeMarkdownLinksLinearGo(p)
		p = escapeAllResidualLtInProseLinearGo(p, allowPdfPageMarkers)
		p = escapePostStripProseFencesGo(p)
		segs[idx] = p
	}
	finalOut := strings.Join(segs, "")
	if strings.Contains(finalOut, "```") || strings.Contains(finalOut, "~~~") {
		_, reSegs := recognizeAndHardenMarkdownFencesGo(finalOut, true)
		for idx, seg := range reSegs {
			if idx%2 == 1 {
				reSegs[idx] = cleanCodeFenceSegmentGo(seg)
				continue
			}
			p := stripInvisibleSmugglingCharsGo(seg)
			p = neutralizeAllUnsafeMarkdownLinksLinearGo(p)
			p = escapeAllResidualLtInProseLinearGo(p, allowPdfPageMarkers)
			p = escapePostStripProseFencesGo(p)
			reSegs[idx] = p
		}
		finalOut = strings.Join(reSegs, "")
	}
	if safeOffset > 0 && forceLeadingNL && !strings.HasPrefix(finalOut, "\n\n") {
		if strings.HasPrefix(finalOut, "\n") {
			return "\n" + finalOut
		}
		return "\n\n" + finalOut
	}
	return finalOut
}

func sliceMarkdownWithOffsetAndMaxCharsFullDocGo(
	fullMD string,
	offset int,
	maxChars int,
	allowPdfPageMarkers bool,
) (finalMD string, totalChars, returnedChars int, truncated bool, nextOffset *int) {
	totalChars = len(fullMD)
	safeOffset := offset
	if safeOffset < 0 {
		safeOffset = 0
	}
	if safeOffset > totalChars {
		safeOffset = totalChars
	}
	// Align offset to valid UTF-8 rune boundary.
	for safeOffset > 0 && safeOffset < totalChars && (fullMD[safeOffset]&0xC0) == 0x80 {
		safeOffset--
	}

	windowSrc := fullMD[safeOffset:]
	if maxChars > 0 && len(windowSrc) > maxChars {
		cut := maxChars
		for cut > 0 && cut < len(windowSrc) && (windowSrc[cut]&0xC0) == 0x80 {
			cut--
		}
		minCut := int(float64(maxChars) * 0.6)
		if paraBreak := strings.LastIndex(windowSrc[:cut], "\n\n"); paraBreak >= minCut {
			cut = paraBreak
		} else if lineBreak := strings.LastIndexByte(windowSrc[:cut], '\n'); lineBreak >= minCut {
			cut = lineBreak
		} else if spaceBreak := strings.LastIndexByte(windowSrc[:cut], ' '); spaceBreak >= minCut {
			cut = spaceBreak
		}
		rawSliced := strings.TrimRight(windowSrc[:cut], " \t\r\n")
		step := len(rawSliced)
		if step == 0 {
			step = cut
		}
		nextOff := safeOffset + step
		if nextOff > totalChars {
			nextOff = totalChars
		}
		closed := sanitizeMarkdownPageSliceFullDocGo(fullMD, safeOffset, rawSliced, allowPdfPageMarkers)
		return closed, totalChars, len(closed), true, &nextOff
	}

	if safeOffset > 0 {
		cleanSlice := sanitizeMarkdownPageSliceFullDocGo(fullMD, safeOffset, windowSrc, allowPdfPageMarkers)
		return cleanSlice, totalChars, len(cleanSlice), false, nil
	}
	return windowSrc, totalChars, len(windowSrc), false, nil
}

// SliceMarkdown returns the page of fullMD that starts at offset and has at most maxChars bytes (0 is no limit). It ends
// at a paragraph, line or word where it can, and closes a code block it cuts. next is nil at the end of the document.
func SliceMarkdown(fullMD string, offset, maxChars int) (page string, next *int) {
	page, _, _, _, next = sliceMarkdownWithOffsetAndMaxCharsFullDocGo(fullMD, offset, maxChars, false)
	return page, next
}

// SliceMarkedPDF is SliceMarkdown for the text of a PDF with `<!-- page N -->` markers, which it keeps.
func SliceMarkedPDF(fullMD string, offset, maxChars int) (page string, next *int) {
	page, _, _, _, next = sliceMarkdownWithOffsetAndMaxCharsFullDocGo(fullMD, offset, maxChars, true)
	return page, next
}

// FinalizeScrapedMarkdown strips frontmatter, sanitizes inline HTML and unsafe Markdown links, collapses animated
// counter tickers, optionally normalizes PDF layout whitespace, and applies offset/maxChars pagination with
// automatic code-fence / code-span closure.
func FinalizeScrapedMarkdown(md, baseURL string, opts FullExtractOptions) (finalMD string, totalChars, returnedChars int, truncated bool, nextOffset *int) {
	effectiveBase := strings.TrimSpace(baseURL)
	if effectiveBase == "" {
		effectiveBase = strings.TrimSpace(opts.BaseURL)
	}
	bounded := truncateUTF8SafeFullDocGo(md, maxSanitizeMarkdownScanBytes)
	body := bounded
	if !opts.IsPDF {
		_, _, body = ParseMarkdownFrontmatter(bounded)
	}
	bodyTrimmed := strings.TrimSpace(body)
	if bodyTrimmed == "" {
		return "", 0, 0, false, nil
	}

	if opts.PreserveOriginMD && strings.Contains(bodyTrimmed, "schema.org") {
		parts := SplitMarkdownByCodeFences(bodyTrimmed)
		for idx, part := range parts {
			if idx%2 == 1 && len(part) < 32768 && strings.Contains(part, "schema.org") {
				if reSchemaFenceOnlyFullDocGo.MatchString(strings.TrimSpace(part)) {
					parts[idx] = ""
				}
			}
		}
		bodyTrimmed = strings.Join(parts, "")
	}

	sanitized := SanitizeMarkdownWithOptions(bodyTrimmed, effectiveBase, opts.AllowPdfPageMarkers)
	if !opts.PreserveOriginMD && !opts.IsPDF {
		parts := SplitMarkdownByCodeFences(sanitized)
		for idx, seg := range parts {
			if idx%2 == 0 {
				parts[idx] = CollapseAnimatedCounterTickers(seg)
			}
		}
		sanitized = strings.Join(parts, "")
	}
	if opts.IsPDF {
		sanitized = CleanPDFMarkdown(sanitized)
	}
	if !opts.IncludeImages && strings.Contains(sanitized, "![") {
		parts := SplitMarkdownByCodeFences(sanitized)
		for idx, seg := range parts {
			if idx%2 == 0 {
				parts[idx] = stripMarkdownImagesLinearFullDocGo(seg)
			}
		}
		sanitized = strings.Join(parts, "")
	}
	if opts.RedactPII {
		sanitized = redactPIIMarkdownSafeFullDocGo(sanitized)
	}
	sanitized = SanitizeMarkdownWithOptions(sanitized, effectiveBase, opts.AllowPdfPageMarkers)
	sanitized = trimASCIIWhitespaceLinearGo(collapseExcessBlankLinesGo(sanitized))
	return sliceMarkdownWithOffsetAndMaxCharsFullDocGo(sanitized, opts.Offset, opts.MaxChars, opts.AllowPdfPageMarkers)
}
