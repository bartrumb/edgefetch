package extract

import "strings"

// siteMarker names a platform or framework by text that only its pages contain. One group of anyOf is enough, and every
// string of that group must occur.
type siteMarker struct {
	name   string
	anyOf  [][]string
	signal string
}

// findSiteMarker returns the first marker that occurs in the page, or nil. More specific markers come first in each list.
func findSiteMarker(page string, markers []siteMarker) *siteMarker {
	for i := range markers {
		for _, group := range markers[i].anyOf {
			if hasAllMarkers(page, group) {
				return &markers[i]
			}
		}
	}
	return nil
}

func hasAllMarkers(s string, markers []string) bool {
	for _, marker := range markers {
		if !strings.Contains(s, marker) {
			return false
		}
	}
	return true
}

func hasAnyMarker(s string, markers ...string) bool {
	for _, marker := range markers {
		if strings.Contains(s, marker) {
			return true
		}
	}
	return false
}

// platformHostSuffixes are the domains on which a platform hosts its customers' sites.
var platformHostSuffixes = []struct{ suffix, platform string }{
	{".myshopify.com", "shopify"},
	{".notion.site", "notion"},
	{".godaddysites.com", "godaddy-builder"},
	{".jimdosite.com", "jimdo"},
	{".bigcartel.com", "big-cartel"},
	{".square.site", "square-online"},
	{".mybigcommerce.com", "bigcommerce"},
	{".mykajabi.com", "kajabi"},
	{".teachable.com", "teachable"},
	{".thinkific.com", "thinkific"},
	{".blogspot.com", "blogger"},
	{".framer.website", "framer"},
	{".my.site.com", "salesforce-experience-cloud"},
}

// markdownPlatformMarkers apply to Markdown that the origin server itself returned.
var markdownPlatformMarkers = []siteMarker{
	{"mintlify", [][]string{
		{"built and hosted on [Mintlify]"},
		{"mintlify.com"},
		{"> ## Documentation Index", "## Agent Instructions"},
		{"> ## Documentation Index", "?ask="},
	}, "md:mintlify"},
	{"gitbook", [][]string{{"This documentation is published with GitBook."}}, "md:gitbook"},
	{"readme", [][]string{{"agentTools:", "projectIndex:"}}, "md:readme-frontmatter"},
	{"bigcommerce", [][]string{{"cdn11.bigcommerce.com/s-"}}, "md:bigcommerce-cdn"},
	{"typo3", [][]string{{"/fileadmin/", "/extension-storage/_processed_/"}, {"/fileadmin/", "cHash="}}, "md:typo3-paths"},
}

var markdownFrameworkMarkers = []siteMarker{
	{"astro", [][]string{{"/_astro/"}}, "md:astro-assets"},
	{"nextjs", [][]string{{"/_next/"}}, "md:nextjs-assets"},
}

// wooCommerceMarker is apart from the list because it also refines a page already known as WordPress.
var wooCommerceMarker = []siteMarker{
	{"woocommerce", [][]string{{"/wp-content/plugins/woocommerce/"}, {"/wp-content/", "woocommerce"}}, "html:woocommerce"},
}

var htmlPlatformMarkers = []siteMarker{
	{"shopify", [][]string{{"shopify.exit_interstitial"}, {"Shopify.shop ="}, {"shopify-digital-wallet"}, {"cdn.shopify.com/s/files/", "Shopify"}}, "html:shopify"},
	{"wordpress", [][]string{{"/wp-content/", "/wp-includes/"}}, "html:wp-content+wp-includes"},
	{"squarespace", [][]string{{"<!-- This is Squarespace. -->"}, {"Static.SQUARESPACE_CONTEXT"}}, "html:squarespace"},
	{"wix", [][]string{{`id="wix-viewer-model"`}, {`id='wix-viewer-model'`}}, "html:wix-viewer-model"},
	{"webflow", [][]string{{"data-wf-site="}, {"<!-- This site was created in Webflow."}}, "html:webflow"},
	{"notion", [][]string{{"data-notion-html="}}, "html:notion"},
	{"ghost", [][]string{{`id="gh-members-styles"`}, {"data-ghost="}}, "html:ghost"},
	{"drupal", [][]string{{"data-drupal-link-system-path="}}, "html:drupal"},
	{"joomla", [][]string{{`class="joomla-script-options`}}, "html:joomla"},
	{"blogger", [][]string{{`xmlns:b='http://www.google.com/2005/gml/b'`}, {`xmlns:b="http://www.google.com/2005/gml/b"`}}, "html:blogger"},
	{"big-cartel", [][]string{{"<!-- Served from Big Cartel Storefront -->"}}, "html:big-cartel"},
	{"square-online", [][]string{{`data-role="square-online-featureflags"`}}, "html:square-online"},
	{"opencart", [][]string{{"catalog/view/theme/", "route="}}, "html:opencart"},
	{"thinkific", [][]string{{"window.Thinkific"}}, "html:thinkific"},
	{"teachable", [][]string{{"teachablecdn.com", "/l/_next/"}}, "html:teachable"},
	{"podia", [][]string{{"cdn.podia.com/assets/storefront"}}, "html:podia"},
	{"bubble", [][]string{{"window.bubble_session_uid"}}, "html:bubble"},
	{"duda", [][]string{{"window.dmAPI", "cdn-website.com"}}, "html:duda"},
	{"substack", [][]string{{"substackcdn.com/bundle/static/"}, {"window._preloads"}}, "html:substack"},
	{"docusaurus", [][]string{{`id="__docusaurus"`}}, "html:docusaurus"},
	{"vitepress", [][]string{{`class="VPContent`}, {"vitepress-theme-appearance"}}, "html:vitepress"},
	{"mkdocs-material", [][]string{{"data-md-component="}}, "html:mkdocs-material"},
	{"docsify", [][]string{{"window.$docsify"}}, "html:docsify"},
	{"swagger-ui", [][]string{{"swagger-ui-bundle.js", `id="swagger-ui"`}}, "html:swagger-ui"},
	{"storybook", [][]string{{"sb-manager/", "STORYBOOK_"}}, "html:storybook"},
}

var htmlFrameworkMarkers = []siteMarker{
	{"nextjs-pages", [][]string{{"data-next-head="}}, "html:data-next-head"},
	{"nextjs-app", [][]string{{"/_next/static/immutable/"}, {`data-precedence="next"`}, {"self.__next_f.push("}}, "html:nextjs-app"},
	{"nextjs", [][]string{{`id="__NEXT_DATA__"`}, {"/_next/static/"}}, "html:nextjs"},
	{"nuxt", [][]string{{"/_nuxt/"}, {`id="__NUXT_DATA__"`}}, "html:nuxt"},
	{"sveltekit", [][]string{{"/_app/immutable/"}, {"data-sveltekit-"}}, "html:sveltekit"},
	{"astro", [][]string{{"/_astro/"}, {"data-astro-cid-"}}, "html:astro"},
	{"qwik", [][]string{{"q:container="}}, "html:qwik"},
	{"solid", [][]string{{"data-hk=", "_$HY"}}, "html:solid"},
	{"inertia", [][]string{{`data-page="{&quot;component&quot;`}, {`data-page='{"component"`}}, "html:inertia-data-page"},
	{"livewire", [][]string{{"livewireautofill"}, {"wire:snapshot="}}, "html:livewire"},
	{"blazor", [][]string{{`id="blazor-error-ui"`}, {"_framework/blazor."}}, "html:blazor"},
	{"angular", [][]string{{`ng-version="`}, {`id="ng-state"`}}, "html:angular"},
	{"angularjs", [][]string{{"ng-app="}}, "html:angularjs"},
	{"ember", [][]string{{`/config/environment"`}}, "html:ember"},
	{"gatsby", [][]string{{`id="___gatsby"`}}, "html:gatsby"},
	{"react-router-v7", [][]string{{"/assets/manifest-", "entry.client-"}}, "html:react-router-v7"},
	{"remix", [][]string{{"window.__remixContext"}}, "html:remix"},
	{"htmx", [][]string{{"hx-get="}, {"hx-post="}, {"hx-boost="}}, "html:htmx"},
	{"alpine", [][]string{{"x-data="}}, "html:alpine"},
}

// generatorRule reads one <meta name="generator"> value in lower case. A platform or framework that is already known
// stays, unless the known platform is the one that replaces names.
type generatorRule struct {
	match     func(generator string) bool
	platform  string
	replaces  string
	framework string
	signal    string
}

// anyPlatform in generatorRule.replaces overrides every platform found before.
const anyPlatform = "*"

func generatorStartsWith(prefix string) func(string) bool {
	return func(s string) bool { return strings.HasPrefix(s, prefix) }
}

func generatorIs(value string) func(string) bool {
	return func(s string) bool { return s == value }
}

var generatorRules = []generatorRule{
	{match: generatorStartsWith("starlight "), platform: "starlight", framework: "astro", signal: "generator:starlight"},
	{match: generatorStartsWith("astro "), framework: "astro", signal: "generator:astro"},
	{match: generatorStartsWith("hugo "), framework: "hugo", signal: "generator:hugo"},
	{match: generatorStartsWith("docusaurus"), platform: "docusaurus", framework: "react", signal: "generator:docusaurus"},
	{match: generatorStartsWith("vitepress"), platform: "vitepress", framework: "vue", signal: "generator:vitepress"},
	{match: generatorStartsWith("vuepress"), platform: "vuepress", framework: "vue", signal: "generator:vuepress"},
	{match: generatorStartsWith("hexo "), framework: "hexo", signal: "generator:hexo"},
	{match: generatorStartsWith("antora "), platform: "antora", signal: "generator:antora"},
	{match: func(g string) bool { return strings.HasPrefix(g, "mkdocs-") && strings.Contains(g, "mkdocs-material") }, platform: "mkdocs-material", replaces: anyPlatform, signal: "generator:mkdocs"},
	{match: generatorStartsWith("mkdocs-"), platform: "mkdocs", replaces: anyPlatform, signal: "generator:mkdocs"},
	{match: generatorStartsWith("jekyll "), framework: "jekyll", signal: "generator:jekyll"},
	{match: generatorStartsWith("eleventy"), framework: "eleventy", signal: "generator:eleventy"},
	{match: generatorStartsWith("next.js"), framework: "nextjs", signal: "generator:nextjs"},
	{match: generatorStartsWith("gatsby"), framework: "gatsby", signal: "generator:gatsby"},
	{match: func(g string) bool { return strings.Contains(g, "woocommerce") }, platform: "woocommerce", replaces: "wordpress", framework: "wordpress", signal: "generator:woocommerce"},
	{match: generatorStartsWith("wordpress"), platform: "wordpress", signal: "generator:wordpress"},
	{match: generatorStartsWith("drupal"), platform: "drupal", signal: "generator:drupal"},
	{match: generatorStartsWith("joomla!"), platform: "joomla", signal: "generator:joomla"},
	{match: generatorStartsWith("ghost "), platform: "ghost", signal: "generator:ghost"},
	{match: func(g string) bool { return g == "webflow" || strings.HasPrefix(g, "webflow ") }, platform: "webflow", signal: "generator:webflow"},
	{match: generatorStartsWith("wix.com website builder"), platform: "wix", signal: "generator:wix"},
	{match: generatorIs("blogger"), platform: "blogger", signal: "generator:blogger"},
	{match: generatorIs("big cartel"), platform: "big-cartel", signal: "generator:big-cartel"},
	{match: generatorIs("square online"), platform: "square-online", signal: "generator:square-online"},
	{match: generatorIs("mystmd"), platform: "mystmd", signal: "generator:mystmd"},
	{match: generatorStartsWith("starfield technologies; go daddy"), platform: "godaddy-builder", signal: "generator:godaddy-builder"},
	{match: generatorStartsWith("jimdo"), platform: "jimdo", signal: "generator:jimdo"},
}
