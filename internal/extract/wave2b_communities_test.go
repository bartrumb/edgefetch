package extract

import (
	"fmt"
	"strconv"
	"strings"
	"testing"
)

func TestWave2bVanillaForums(t *testing.T) {
	// 1. Pre-fetch twin resolution + bare /discussions non-match (avoid Bettermode hijack)
	m, ok := ResolveDeclarativeTwin("https://forum.onshape.com/discussion/32195/new-feature-codes")
	if !ok || m == nil || m.AdapterID != "vanilla-forums" {
		t.Fatalf("expected vanilla-forums twin, got ok=%v m=%+v", ok, m)
	}
	if m.FetchURL != "https://forum.onshape.com/api/v2/discussions/32195" {
		t.Fatalf("unexpected fetchUrl: %s", m.FetchURL)
	}
	if bareM, bareOK := ResolveDeclarativeTwin("https://community.example.com/discussions"); bareOK && bareM != nil && bareM.AdapterID == "vanilla-forums" {
		t.Fatalf("bare /discussions must not match vanilla-forums pre-fetch twin (got %+v)", bareM)
	}

	// 2. Single discussion JSON
	singleJSON := `{"discussionID":32195,"type":"discussion","name":"New Feature: Codes","body":"<p>Supports <b>YAML</b> blocks cleanly.</p>","dateInserted":"2026-11-21T17:12:28+00:00","insertUser":{"userID":7,"name":"Alex [Admin]"},"countComments":3,"countViews":120,"canonicalUrl":"https://forum.onshape.com/discussion/32195/new-feature-codes"}`
	doc, okFmt := m.Format(singleJSON)
	if !okFmt || doc == nil {
		t.Fatalf("expected single discussion JSON format success")
	}
	if doc.Title != "New Feature: Codes" || !strings.Contains(doc.Markdown, `Alex \[Admin\]`) || !strings.Contains(doc.Markdown, "YAML") {
		t.Fatalf("unexpected formatted doc: %+v", doc)
	}
	if len(doc.Records) != 1 || doc.PublishedTime != "2026-11-21T17:12:28+00:00" {
		t.Fatalf("unexpected records/date: %+v", doc)
	}

	// 3. List JSON capped at 25
	var items []string
	for i := 1; i <= 30; i++ {
		items = append(items, fmt.Sprintf(`{"discussionID":%d,"name":"Topic %d","dateInserted":"2026-11-20T10:00:00Z","countComments":%d,"insertUser":{"name":"User%d"},"url":"https://forum.onshape.com/discussion/%d/topic-%d"}`, i, i, i, i, i, i))
	}
	listM, okL := ResolveDeclarativeTwin("https://forum.onshape.com/api/v2/discussions")
	if !okL || listM == nil {
		t.Fatalf("expected /api/v2/discussions twin")
	}
	listDoc, okLF := listM.Format("[" + strings.Join(items, ",") + "]")
	if !okLF || listDoc == nil || len(listDoc.Records) != 25 || listDoc.Total == nil || *listDoc.Total != 30 || listDoc.Truncated == nil || !*listDoc.Truncated || listDoc.NextCursor != "25" {
		t.Fatalf("expected 25-record cap with total=30, got %+v", listDoc)
	}

	// 4. 404 JSON rejection
	if _, ok404 := m.Format(`{"message":"Discussion not found.","status":404,"discussionID":999999999}`); ok404 {
		t.Fatalf("expected 404 JSON to be rejected")
	}

	// 5. HTML fallback positive + negative
	htmlPos := `<!doctype html><html><head><title>New Feature: Codes</title></head><body><div class="PageTitle"><h1>New Feature: Codes</h1></div><div id="Discussion_32195" class="ItemDiscussion"><span class="Author"><a class="Username">Alex</a></span><time datetime="2026-11-21T17:12:28+00:00"></time><div class="Item-BodyWrap"><div class="Message userContent"><p>OP content here.</p></div></div></div><ul class="Comments"><li id="Comment_134918" class="ItemComment"><span class="Author"><a class="Username">Sam</a></span><time datetime="2026-11-22T09:00:00Z"></time><div class="Message userContent"><blockquote>Quote text</blockquote><p>Reply body.</p></div></li></ul></body></html>`
	resPos, okHTML := ApplyDeclarativeHTMLExtractor(htmlPos, "https://forum.onshape.com/discussion/32195/new-feature-codes", "", nil)
	if !okHTML || resPos == nil || resPos.ExtractorID != "vanilla-forums" || !strings.Contains(resPos.Markdown, "OP content here.") || !strings.Contains(resPos.Markdown, "> Quote text") {
		t.Fatalf("expected vanilla-forums HTML extraction, got ok=%v res=%+v", okHTML, resPos)
	}
	if resNeg, okNeg := ApplyDeclarativeHTMLExtractor(`<html><head><title>Onshape</title></head><body><div>Not found</div></body></html>`, "https://forum.onshape.com/discussion/999/none", "", nil); okNeg || resNeg != nil {
		t.Fatalf("expected vanilla-forums HTML 404 to return nil")
	}
}

func TestWave2bClassicForumPack(t *testing.T) {
	// 1. Invision Community (IPS) with Pinned badge & quote
	ipsHTML := `<!doctype html><html><head><title>Topic</title></head><body><h1 class="ipsType_pageTitle"><span class="ipsBadge">Pinned</span> Guide to Setup</h1><article id="elComment_101" class="cPost ipsComment"><div class="cAuthorPane_author"><a href="/u/1">RiderOne</a></div><time datetime="2026-11-11T21:10:35Z"></time><div data-role="commentContent" class="ipsType_richText"><blockquote class="ipsQuote" data-ipsquote-username="PrevUser"><div class="ipsQuote_citation">PrevUser said:</div><div class="ipsQuote_contents"><p>Prior claim.</p></div></blockquote><p>Verified answer.</p></div></article></body></html>`
	ipsRes, okIPS := ApplyDeclarativeHTMLExtractor(ipsHTML, "https://gtaforums.com/topic/1007946-guide/", "", nil)
	if !okIPS || ipsRes == nil || ipsRes.ExtractorID != "classic-forum-pack" || ipsRes.Title != "Guide to Setup" || !strings.Contains(ipsRes.Markdown, "> PrevUser said:") || !strings.Contains(ipsRes.Markdown, "Verified answer.") {
		t.Fatalf("unexpected IPS extraction: ok=%v res=%+v", okIPS, ipsRes)
	}

	// 2. vBulletin vB3/4 + HTTP 200 vBulletin Message soft-404 rejection
	vbHTML := `<!doctype html><html><head><title>Color Conversion - Doom9's Forum</title></head><body><h1 class="main-title">Color Conversion</h1><table id="post555"><tr><td class="thead">21st November 2026, 22:02</td></tr><tr><td><a class="bigusername">Katie</a><div id="post_message_555"><div class="smallfont">Quote:</div><table><tr><td class="alt2">Originally Posted by <strong>Bob</strong><div>BT.709 matrix</div></td></tr></table><p>Use Rec.709.</p></div></td></tr></table></body></html>`
	vbRes, okVB := ApplyDeclarativeHTMLExtractor(vbHTML, "https://forum.doom9.org/showthread.php?t=187224", "", nil)
	if !okVB || vbRes == nil || vbRes.ExtractorID != "classic-forum-pack" || !strings.Contains(vbRes.Markdown, "Use Rec.709.") || !strings.Contains(vbRes.Markdown, "— **Katie** · 2026-11-21T22:02:00\n") {
		t.Fatalf("unexpected vB3/4 extraction: ok=%v res=%+v", okVB, vbRes)
	}
	vbSoft404 := `<!doctype html><html><head><title>Doom9's Forum</title></head><body><table class="tborder"><tr><td class="tcat">vBulletin Message</td></tr><tr><td class="panelsurround">Invalid Thread specified.</td></tr></table></body></html>`
	if resS, okS := ApplyDeclarativeHTMLExtractor(vbSoft404, "https://forum.doom9.org/showthread.php?t=999999999", "", nil); okS || resS != nil {
		t.Fatalf("expected vBulletin HTTP 200 soft-404 to be rejected, got %+v", resS)
	}

	// 3. vBulletin 5 Connect
	vb5HTML := `<!doctype html><html><head><title>vB5 Thread</title></head><body><h1>vB5 Thread</h1><div class="b-post" id="post_901"><div class="b-userinfo__details"><a href="/u">User5</a></div><time datetime="2026-11-20T12:00:00Z"></time><div class="js-post__content-text"><blockquote class="b-quote"><p>Quoted text</p></blockquote><p>Modern vB5 body.</p></div></div></body></html>`
	vb5Res, okVB5 := ApplyDeclarativeHTMLExtractor(vb5HTML, "https://forum.example.org/forum/thread/901", "", nil)
	if !okVB5 || vb5Res == nil || vb5Res.ExtractorID != "classic-forum-pack" || !strings.Contains(vb5Res.Markdown, "Modern vB5 body.") {
		t.Fatalf("unexpected vB5 extraction: ok=%v res=%+v", okVB5, vb5Res)
	}

	// 4. phpBB positive & 404 rejection
	phpHTML := `<!doctype html><html><head><title>UDP Multicast</title></head><body><h2 class="topic-title"><a href="./viewtopic.php?t=343634">UDP Multicast</a></h2><div id="p2083941" class="post has-profile"><dl class="postprofile"><dt><a class="username">TCTBEATZ</a></dt></dl><div class="postbody"><p class="author"><a class="postedTime">Sat Nov 21, 2026 1:21 pm</a></p><div id="post_content2083941"><div class="content"><blockquote><cite>Dev wrote:</cite>Old line</blockquote><p>Packet capture details.</p></div></div></div></div></body></html>`
	phpRes, okPHP := ApplyDeclarativeHTMLExtractor(phpHTML, "https://forum.image-line.com/viewtopic.php?t=343634", "", nil)
	if !okPHP || phpRes == nil || phpRes.ExtractorID != "classic-forum-pack" || phpRes.Author != "TCTBEATZ" || !strings.Contains(phpRes.Markdown, "Packet capture details.") {
		t.Fatalf("unexpected phpBB extraction: ok=%v res=%+v", okPHP, phpRes)
	}
	if resP404, okP404 := ApplyDeclarativeHTMLExtractor(`<html><head><title>Forum | Information</title></head><body><p>The requested topic does not exist.</p></body></html>`, "https://forum.image-line.com/viewtopic.php?t=999999", "", nil); okP404 || resP404 != nil {
		t.Fatalf("expected phpBB 404 to be rejected")
	}

	// 5. XenForo non-preemption
	xfHTML := `<!doctype html><html><head><title>XF Thread</title></head><body><h1 class="p-title-value">XF Thread</h1><article class="message message--post"><div class="bbWrapper"><p>XenForo post</p></div></article></body></html>`
	xfRes, okXF := ApplyDeclarativeHTMLExtractor(xfHTML, "https://forums.electricbikereview.com/threads/test.123/", "", nil)
	if !okXF || xfRes == nil || xfRes.ExtractorID != "xenforo-thread" {
		t.Fatalf("expected xenforo-thread not to be preempted, got %+v", xfRes)
	}
}

func TestWave2bModernCommunityPack(t *testing.T) {
	// 1. Higher Logic: `.messagetitle` preferred over `#PageTitleH1` board name + HTTP 200 soft-404 rejection
	hlHTML := `<!doctype html><html><head><title>Black screen after upgrade</title></head><body><h1 id="PageTitleH1">VMware Workstation</h1><div class="messagetitle-container"><span class="messagetitle">Black screen after upgrade</span></div><ul id="DiscussionContentContainer"><li class="depth0"><a id="NameLink1" biobubblekey="1">BurkSchu</a><span class="timeAgoFormat">Posted 3 days ago</span><div class="messageContentColumn"><p>Disable 3D acceleration.</p></div></li></ul></body></html>`
	hlRes, okHL := ApplyDeclarativeHTMLExtractor(hlHTML, "https://community.broadcom.com/vmware-cloud-foundation/discussion/black-screen", "", nil)
	if !okHL || hlRes == nil || hlRes.ExtractorID != "modern-community-pack" || hlRes.Title != "Black screen after upgrade" {
		t.Fatalf("expected Higher Logic .messagetitle over #PageTitleH1, got ok=%v res=%+v", okHL, hlRes)
	}
	if hlRes.PublishedTime != "" {
		t.Fatalf("expected relative 'Posted 3 days ago' not to emit fake ISO date, got %q", hlRes.PublishedTime)
	}
	hlSoft404 := `<!doctype html><html><head><title>Forum | Information</title></head><body><div>Error Code: 8f2b1c4a-9999-4444-8888-1234567890ab</div></body></html>`
	if resS404, okS404 := ApplyDeclarativeHTMLExtractor(hlSoft404, "https://community.broadcom.com/vmware-cloud-foundation/discussion/nonexistent-999", "", nil); okS404 || resS404 != nil {
		t.Fatalf("expected Higher Logic HTTP 200 soft-404 to be rejected")
	}
	hlSoft404InContainer := `<!doctype html><html><head><title>Community</title></head><body><h1 id="PageTitleH1">Board</h1><ul id="DiscussionContentContainer"><li><div class="messageContentColumn">The discussion you requested could not be found. Error Code: 1234-abcd</div></li></ul></body></html>`
	if resSC, okSC := ApplyDeclarativeHTMLExtractor(hlSoft404InContainer, "https://community.broadcom.com/discussion/missing-2", "", nil); okSC || resSC != nil {
		t.Fatalf("expected Higher Logic soft-404 inside #DiscussionContentContainer to be rejected, got %+v", resSC)
	}
	hlShortCodeInContainer := `<!doctype html><html><head><title>Community</title></head><body><h1 id="PageTitleH1">Board</h1><ul id="DiscussionContentContainer"><li><div class="messageContentColumn">Error Code: 9999-dead</div></li></ul></body></html>`
	if resShort, okShort := ApplyDeclarativeHTMLExtractor(hlShortCodeInContainer, "https://community.broadcom.com/discussion/missing-3", "", nil); okShort || resShort != nil {
		t.Fatalf("expected short Higher Logic Error Code notice inside #DiscussionContentContainer to be rejected, got %+v", resShort)
	}
	longTroubleshootBody := strings.Repeat("When upgrading the hypervisor host and restarting the management agent, verify network adapter bindings and storage controller firmware levels before retrying. ", 4) + "Error Code: ERR-500 appears in vmkernel logs until driver reload completes."
	hlLongValid := `<!doctype html><html><head><title>Troubleshooting ERR-500</title></head><body><h1 id="PageTitleH1">Board</h1><div class="messagetitle-container"><span class="messagetitle">Troubleshooting ERR-500</span></div><ul id="DiscussionContentContainer"><li><div class="messageContentColumn"><p>` + longTroubleshootBody + `</p></div></li></ul></body></html>`
	if resLong, okLong := ApplyDeclarativeHTMLExtractor(hlLongValid, "https://community.broadcom.com/discussion/err-500-guide", "", nil); !okLong || resLong == nil || !strings.Contains(resLong.Markdown, "Error Code: ERR-500") {
		t.Fatalf("expected legitimate long Higher Logic troubleshooting post citing Error Code: ERR-500 to be preserved, got ok=%v res=%+v", okLong, resLong)
	}

	// 2. Bettermode: rendered SSR DOM only — NEVER parse/emit window['__BM_DATA__'] guest JWT!
	bmHTML := `<!doctype html><html><head><title>FlutterFlow Story Viewer</title><script>window.BM=window.Tribe;window['__BM_DATA__']={"accessToken":"eyJhbGciOiJIUzI1NiJ9.SECRET_JWT_PAYLOAD.sig"};</script></head><body><main><h1>How to Build Story Viewer</h1><div class="post-member-bar"><a href="/member/jesse">Jesse Glenelg</a></div><time dateTime="11/27/2026 9:46 AM">18 hours ago</time><article class="prose"><p>Use PageView controller.</p></article></main></body></html>`
	bmRes, okBM := ApplyDeclarativeHTMLExtractor(bmHTML, "https://community.flutterflow.io/discussions/post/how-to-build-story-viewer", "", nil)
	if !okBM || bmRes == nil || bmRes.ExtractorID != "modern-community-pack" || bmRes.Author != "Jesse Glenelg" {
		t.Fatalf("unexpected Bettermode extraction: ok=%v res=%+v", okBM, bmRes)
	}
	if strings.Contains(bmRes.Markdown, "SECRET_JWT_PAYLOAD") || strings.Contains(bmRes.Markdown, "accessToken") {
		t.Fatalf("Bettermode must NEVER leak __BM_DATA__ JWT!")
	}

	// 3. Circle offline fixture + CF 403 shell rejection
	circleHTML := `<!doctype html><html><head><title>Q4 Roadmap</title><script>window.CIRCLE_APP_VERSION="2.4.0";window.CDN_HOST="https://assets-v2.circle.so";</script></head><body><article class="post-card"><h1 class="post-show__title">Q4 Roadmap</h1><span class="post-author__name">Elena</span><time datetime="2026-11-15T14:00:00Z"></time><div class="post__body"><p>Shipping offline mode.</p></div></article></body></html>`
	cRes, okC := ApplyDeclarativeHTMLExtractor(circleHTML, "https://community.example.com/c/announcements/q4-roadmap-thread", "", nil)
	if !okC || cRes == nil || cRes.ExtractorID != "modern-community-pack" || !strings.Contains(cRes.Markdown, "Shipping offline mode.") {
		t.Fatalf("unexpected Circle extraction: ok=%v res=%+v", okC, cRes)
	}
	if cCF, okCF := ApplyDeclarativeHTMLExtractor(`<html><head><title>Just a moment...</title></head><body><div class="cf-browser-verification">Checking your browser</div></body></html>`, "https://community.example.com/c/announcements/q4", "", nil); okCF || cCF != nil {
		t.Fatalf("expected Cloudflare challenge page to be rejected")
	}
}

func TestWave2bClassicForumPostCapAndVerticalScopeIsolation(t *testing.T) {
	// 1. An 80-post phpBB thread still counts Total=80 while capping rendered/extracted records at 60
	var sb strings.Builder
	sb.WriteString(`<!doctype html><html><head><title>Long Topic</title></head><body><h2 class="topic-title">Long Topic</h2>`)
	for i := 1; i <= 80; i++ {
		sb.WriteString(`<div id="p`)
		sb.WriteString(strconv.Itoa(1000 + i))
		sb.WriteString(`" class="post has-profile"><dl class="postprofile"><dt><a class="username">User`)
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(`</a></dt></dl><div class="postbody"><div class="content"><p>Message body number `)
		sb.WriteString(strconv.Itoa(i))
		sb.WriteString(`.</p></div></div></div>`)
	}
	sb.WriteString(`</body></html>`)
	res, ok := ApplyDeclarativeHTMLExtractor(sb.String(), "https://forum.image-line.com/viewtopic.php?t=55555", "", nil)
	if !ok || res == nil || res.ExtractorID != "classic-forum-pack" {
		t.Fatalf("expected classic-forum-pack phpBB extraction, got ok=%v res=%+v", ok, res)
	}
	if res.Total == nil || *res.Total != 80 {
		t.Fatalf("expected Total=80, got %+v", res.Total)
	}
	if len(res.Records) != 60 || res.Truncated == nil || !*res.Truncated || !strings.Contains(res.Markdown, "Message body number 60.") || strings.Contains(res.Markdown, "Message body number 61.") {
		t.Fatalf("expected 60-post cap in Records/Markdown, got len=%d", len(res.Records))
	}

	// 2. VerticalScope XenForo 2 (MessageCard + bbWrapper) must not be preempted by classic-forum-pack
	vsHTML := `<!doctype html><html><head><title>Trail Bike</title></head><body><h1 class="MessageCard__thread-title">Trail Bike</h1><div class="MessageCard js-post" data-author="Rider1"><div class="bbWrapper"><p>Solid fork setup.</p></div></div></body></html>`
	vsRes, okVS := ApplyDeclarativeHTMLExtractor(vsHTML, "https://www.mtbr.com/threads/trail-bike.1249288/", "", nil)
	if !okVS || vsRes == nil || vsRes.ExtractorID != "xenforo-thread" {
		t.Fatalf("expected VerticalScope XenForo 2 to route to xenforo-thread, got ok=%v res=%+v", okVS, vsRes)
	}
}
