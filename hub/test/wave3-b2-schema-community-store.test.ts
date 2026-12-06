import assert from 'node:assert/strict';
import { readFileSync } from 'node:fs';
import { resolve } from 'node:path';
import test from 'node:test';
import { getKnownTelemetryAdapterIds } from '../src/dev-telemetry';
import { validateSingleErrorEvent } from '../../telemetry/src/index';
import { resolveSiteExtractorTwin } from '../src/extractors/registry';
import { postExtractHtml } from './post-fetch-wasm';
import { classifyContentState } from '../src/waf';
import { callCoreWasmRaw } from '../src/wasm-bridge';
import { registerWave3B2CatDTests, WAVE3_B2_CAT_D_IDS } from './wave3-b2-cat-d';
import { registerWave3B2CatETests, WAVE3_B2_CAT_E_IDS } from './wave3-b2-cat-e';
import { registerWave3B2CatFGHTests, WAVE3_B2_CAT_FGH_IDS } from './wave3-b2-cat-fgh';
import { registerWave3B2CatITests, WAVE3_B2_CAT_I_IDS } from './wave3-b2-cat-i';

registerWave3B2CatDTests();
registerWave3B2CatETests();
registerWave3B2CatFGHTests();
registerWave3B2CatITests();

const noopHtmlToMd = () => ({ markdown: '', links: [] as string[] });

test('Wave 3 B2 Integration: All 37 adapter telemetry IDs and cross-category alphabetical precedence invariants', () => {
  const allB2Ids = [
    ...WAVE3_B2_CAT_D_IDS,
    ...WAVE3_B2_CAT_E_IDS,
    ...WAVE3_B2_CAT_FGH_IDS,
    ...WAVE3_B2_CAT_I_IDS,
  ];
  assert.equal(allB2Ids.length, 37, 'Batch B2 must cover all 37 adapters (#234-#270)');

  for (const id of allB2Ids) {
    assert.ok(getKnownTelemetryAdapterIds().has(id), `Missing getKnownTelemetryAdapterIds(): ${id}`);
    assert.equal(
      validateSingleErrorEvent({
        schemaVersion: 1,
        version: '2.8.32',
        runtime: 'workers',
        os: 'cloudflare',
        arch: 'v8',
        mode: 'hub',
        spanName: 'edgefetch.scrape',
        adapterId: id,
        wafVendor: '',
        httpStatus: 500,
        errorClass: 'timeout',
      }).ok,
      true,
      `Missing telemetry/src/index.ts VALID_ADAPTER_IDS: ${id}`,
    );
  }

  // 1. Cross-category precedence: schema-faq-howto (`f`) yields to schema-recipe (`r`) on Recipe + FAQPage @graph
  const recipeFaqHtml =
    '<!doctype html><html><head><title>Grandma Pie</title><script type="application/ld+json">' +
    JSON.stringify({
      '@context': 'https://schema.org',
      '@graph': [
        {
          '@type': ['WebPage', 'FAQPage'],
          mainEntity: [{ '@type': 'Question', name: 'Can I freeze it?', acceptedAnswer: { '@type': 'Answer', text: 'Yes, up to 3 months.' } }],
        },
        {
          '@type': 'Recipe',
          name: 'Grandma Apple Pie',
          recipeIngredient: ['6 apples', '1 cup sugar', '2 pie crusts'],
          recipeInstructions: [{ '@type': 'HowToStep', text: 'Bake at 375F for 45 minutes.' }],
        },
      ],
    }) +
    '</script></head><body><h1>Grandma Apple Pie</h1></body></html>';
  const recipeOut = postExtractHtml(recipeFaqHtml, 'https://baking.example.org/apple-pie', '');
  assert.equal(recipeOut?.extractorId, 'schema-recipe');

  // 2. Cross-category precedence: schema-localbusiness yields to shopify on Shopify store with LocalBusiness + Product JSON-LD
  const shopifyLbHtml =
    '<!doctype html><html><head><title>Roast Beans</title><script>Shopify.shop = "roaster.myshopify.com";</script>' +
    '<script type="application/ld+json">' +
    JSON.stringify({
      '@context': 'https://schema.org',
      '@graph': [
        { '@type': 'LocalBusiness', name: 'City Roasters', telephone: '555-0199', address: { '@type': 'PostalAddress', streetAddress: '10 Main St' } },
        { '@type': 'Product', name: 'Single Origin Roast', offers: { '@type': 'Offer', price: '18.00', priceCurrency: 'USD' } },
      ],
    }) +
    '</script></head><body><h1>Single Origin Roast</h1></body></html>';
  const shopLbOut = postExtractHtml(shopifyLbHtml, 'https://cityroasters.example.com/products/single-origin', '');
  assert.notEqual(shopLbOut?.extractorId, 'schema-localbusiness');

  // 3. Cross-category precedence: square-online yields on Square restaurant vertical -> square-toast-menu, keeps retail -> square-online
  const sqRestHtml =
    '<!doctype html><html><head><title>Online Menu</title></head><body><!--square-online-featureflags--><div id="app"></div>' +
    '<script>window.__BOOTSTRAP_STATE__ = {"selectedVertical":"restaurant","verticalV4":"quick-serve-restaurant","squareMerchantId":"MLR9988","storeInfo":{"name":"Corner Taco","currency":"USD","store_mode":"pickup","accepting_orders":true},"commerceLinks":{"categories":{"1":{"name":"Online Menu","site_link":"/shop/online-menu/TACOS"}}}};</script></body></html>';
  assert.equal(
    postExtractHtml(sqRestHtml, 'https://cornertaco.square.site/shop/online-menu/TACOS', '')?.extractorId,
    'square-toast-menu',
  );
  const sqRetailHtml =
    '<!doctype html><html><head><title>Ceramic Mug</title></head><body><!--square-online-featureflags--><div id="app"></div>' +
    '<script>window.__BOOTSTRAP_STATE__ = {"storeInfo":{"merchant_id":"M998","currency":"USD","store_mode":"pickup","accepting_orders":true},"commerceLinks":{"categories":{"1":{"name":"Ceramics","site_link":"https://www.ceramics.example.com/shop/ceramics/1"}}}};</script></body></html>';
  assert.equal(
    postExtractHtml(sqRetailHtml, 'https://www.ceramics.example.com/product/ceramic-mug/12', '')?.extractorId,
    'square-online',
  );

  // 4. Cross-category precedence: klaviyo-attentive-forms (`k`) yields to shopify (`s`) on normal PDP with Klaviyo script
  const klaviyoPdpHtml =
    '<!doctype html><html><head><title>Trail Pack</title>' +
    '<script src="https://cdn.shopify.com/s/files/1/store.js"></script>' +
    '<script async src="https://static.klaviyo.com/onsite/js/AbCdEf/klaviyo.js?company_id=AbCdEf"></script>' +
    '<script type="application/ld+json">{"@context":"https://schema.org","@type":"Product","name":"Trail Pack","offers":{"@type":"Offer","price":"95.00","priceCurrency":"USD"}}</script>' +
    '</head><body><h1>Trail Pack</h1></body></html>';
  assert.equal(
    postExtractHtml(klaviyoPdpHtml, 'https://gear.example.com/products/trail-pack', '')?.extractorId,
    'shopify',
  );
});

test('Wave 3 B2 Remediation: All 10 Reviewer & Challenger fixes, 2.37MB latency < 75ms, and JSON/RSS formatters', () => {
  // 1-5. Reviewer reg.universal non-hijack probes
  const decisionArticle =
    '<!doctype html><html><head><title>Making a Decision</title><script type="application/ld+json">{"@type":"Article","headline":"Making a Decision"}</script></head><body><article><h1>Making a Decision</h1><p>Engineering decision with precision.</p></article></body></html>';
  assert.notEqual(postExtractHtml(decisionArticle, 'https://blog.example.org/decision', '')?.extractorId, 'company-newsrooms');

  const corpPress =
    '<!doctype html><html><head><title>Acme Corporation</title><script type="application/ld+json">{"@type":"Organization","name":"Acme Corporation"}</script></head><body><a href="/press-releases">Press Releases</a><article><p>About Acme Corporation.</p></article></body></html>';
  assert.notEqual(postExtractHtml(corpPress, 'https://acme.example.com/about', '')?.extractorId, 'ir-portal-pack');

  const standaloneRealtor =
    '<!doctype html><html><head><title>Entity Realty</title><script type="application/ld+json">{"@context":"https://schema.org","@type":"RealEstateAgent","name":"Entity Realty","telephone":"555-0199","address":{"@type":"PostalAddress","streetAddress":"100 Main St"}}</script></head><body><h1>Entity Realty</h1></body></html>';
  assert.equal(postExtractHtml(standaloneRealtor, 'https://realtor.example.com/', '')?.extractorId, 'schema-localbusiness');

  const personifyArticle =
    '<!doctype html><html><head><title>Poetic Devices</title></head><body><article><p>Writers personify nature to evoke emotion.</p><ul><li>Metaphor</li></ul></article></body></html>';
  assert.notEqual(postExtractHtml(personifyArticle, 'https://lit.example.org/devices', '')?.extractorId, 'association-ams-pack');

  const gzPage =
    '<!doctype html><html><head><title>Archive</title></head><body><div class="tar-gz-box"><p>Compressed tar.gz archives.</p><ul><li>tar.gz</li></ul></div></body></html>';
  assert.notEqual(postExtractHtml(gzPage, 'https://tools.example.org/tar-gz-info', '')?.extractorId, 'chambermaster-growthzone');

  const gridEventPage =
    '<!doctype html><html><head><title>Grid Events</title></head><body><div class="gridevent-panel"><p>Handle validevent and avoidevent callbacks.</p><ul><li>onClick</li></ul></div></body></html>';
  assert.notEqual(postExtractHtml(gridEventPage, 'https://ui.example.org/events', '')?.extractorId, 'wild-apricot');

  // 6. schema-localbusiness yields to schema-menu on Restaurant + hasMenu / Menu
  const restHasMenu =
    '<!doctype html><html><head><title>Bistro Foo</title><script type="application/ld+json">' +
    JSON.stringify({
      '@context': 'https://schema.org',
      '@type': 'Restaurant',
      name: 'Bistro Foo',
      telephone: '555-0101',
      address: { '@type': 'PostalAddress', streetAddress: '10 Oak St' },
      hasMenu: { '@type': 'Menu', hasMenuSection: [{ '@type': 'MenuSection', name: 'Mains', hasMenuItem: [{ '@type': 'MenuItem', name: 'Steak' }] }] },
    }) +
    '</script></head><body><h1>Bistro Foo</h1></body></html>';
  assert.equal(postExtractHtml(restHasMenu, 'https://bistrofoo.example.com/menu', '')?.extractorId, 'schema-menu');

  const restGraphMenu =
    '<!doctype html><html><head><title>Bistro Bar</title><script type="application/ld+json">' +
    JSON.stringify({
      '@context': 'https://schema.org',
      '@graph': [
        { '@type': 'Restaurant', name: 'Bistro Bar', telephone: '555-0202', address: { '@type': 'PostalAddress', streetAddress: '20 Pine St' } },
        { '@type': 'Menu', hasMenuSection: [{ '@type': 'MenuSection', name: 'Mains', hasMenuItem: [{ '@type': 'MenuItem', name: 'Pasta' }] }] },
      ],
    }) +
    '</script></head><body><h1>Bistro Bar</h1></body></html>';
  assert.equal(postExtractHtml(restGraphMenu, 'https://bistrobar.example.com/menu', '')?.extractorId, 'schema-menu');

  // 7. schema-dataset / schema-software-app / schema-vehicle yield to Shopify; ["Product","Car"] dealership VDP works
  for (const extra of [
    { '@type': 'Dataset', name: 'Size Chart' },
    { '@type': 'SoftwareApplication', name: 'App' },
    { '@type': 'Vehicle', name: 'Rack Fitment', vehicleIdentificationNumber: '1HGCM82633A004352' },
  ]) {
    const shopHtml =
      '<!doctype html><html><head><title>Item</title><script>Shopify.shop = "demo.myshopify.com";</script><script type="application/ld+json">' +
      JSON.stringify({
        '@context': 'https://schema.org',
        '@graph': [{ '@type': 'Product', name: 'Item', offers: { '@type': 'Offer', price: '19.00', priceCurrency: 'USD' } }, extra],
      }) +
      '</script></head><body><h1>Item</h1></body></html>';
    assert.equal(postExtractHtml(shopHtml, 'https://demo.example.com/products/item', '')?.extractorId, 'shopify');
  }
  const dealerVdp =
    '<!doctype html><html><head><title>2024 Honda Accord</title><script type="application/ld+json">' +
    JSON.stringify({ '@type': ['Product', 'Car'], name: '2024 Honda Accord', vehicleIdentificationNumber: '1HGCV1F30RA000123', brand: 'Honda', model: 'Accord', vehicleModelDate: '2024' }) +
    '</script></head><body><h1>2024 Honda Accord</h1></body></html>';
  assert.equal(postExtractHtml(dealerVdp, 'https://www.hondaofseattle.com/vdp/accord', '')?.extractorId, 'schema-vehicle');

  // 9. klaviyo-attentive-forms & recharge-bold-subscriptions preemption fixes
  const wooKlaviyo =
    '<!doctype html><html><head><title>Trail Boots</title><script async src="https://static.klaviyo.com/onsite/js/AbCdEf/klaviyo.js?company_id=AbCdEf"></script>' +
    '<script type="application/ld+json">{"@context":"https://schema.org","@type":["Thing","Product"],"name":"Trail Boots","offers":{"@type":"Offer","price":"120.00","priceCurrency":"USD"}}</script>' +
    '</head><body class="woocommerce-page single-product"><h1>Trail Boots</h1></body></html>';
  assert.equal(postExtractHtml(wooKlaviyo, 'https://woo.example.com/shop/trail-boots/', '')?.extractorId, 'woocommerce');

  const shopCustomPathKlaviyo =
    '<!doctype html><html><head><title>Trail Boots</title><meta property="og:type" content="product"><script>Shopify.shop="shop.myshopify.com";</script><script src="https://cdn.shopify.com/s/files/1/app.js"></script><script async src="https://static.klaviyo.com/onsite/js/AbCdEf/klaviyo.js?company_id=AbCdEf"></script></head><body><h1>Trail Boots</h1></body></html>';
  assert.notEqual(postExtractHtml(shopCustomPathKlaviyo, 'https://shop.example.com/gear/trail-boots', '')?.extractorId, 'klaviyo-attentive-forms');
  const shopArrayProdKlaviyo =
    '<!doctype html><html><head><title>Trail Boots</title><script>Shopify.shop="shop.myshopify.com";</script><script src="https://cdn.shopify.com/s/files/1/app.js"></script><script async src="https://static.klaviyo.com/onsite/js/AbCdEf/klaviyo.js?company_id=AbCdEf"></script><script type="application/ld+json">{"@context":"https://schema.org","@type":["Thing","https://schema.org/Product"],"name":"Trail Boots","offers":{"@type":"Offer","price":"120.00","priceCurrency":"USD"}}</script></head><body><h1>Trail Boots</h1></body></html>';
  assert.equal(postExtractHtml(shopArrayProdKlaviyo, 'https://shop.example.com/products/trail-boots', '')?.extractorId, 'shopify');

  const rechargeZeroPlansProse =
    '<!doctype html><html><head><title>Single Origin</title><script>Shopify.shop="coffee.myshopify.com";var selling_plans_size = 0;</script><script src="https://static.rechargecdn.com/assets/js/widget.min.js?shop=coffee.myshopify.com"></script><script type="application/ld+json">{"@type":"Product","name":"Single Origin","offers":{"@type":"Offer","price":"18.00","priceCurrency":"USD"}}</script></head><body><h1>Single Origin</h1><p>Subscribe and save 10% on our newsletter!</p></body></html>';
  assert.equal(postExtractHtml(rechargeZeroPlansProse, 'https://coffee.example.com/products/single-origin', '')?.extractorId, 'shopify');

  // 8. 2.37 MB WASM single-adapter latency budget (< 75ms)
  const pad237 = '<p>Storefront catalog description block for layout sizing.</p>'.repeat(40_500);
  const bigKlaviyo = `<!doctype html><html><head><title>Casely</title><script async src="https://static.klaviyo.com/onsite/js/L74p8W/klaviyo.js?company_id=L74p8W"></script></head><body><div class="klaviyo-form-XyZ123" data-klaviyo-form-id="XyZ123">Sign up</div>${pad237}</body></html>`;
  const bigRecharge = `<!doctype html><html><head><title>Coffee</title><script src="https://static.rechargecdn.com/assets/js/widget.min.js?shop=coffee.myshopify.com"></script></head><body><h1>Coffee</h1>${pad237}</body></html>`;
  const bigBranded = `<!doctype html><html><head><title>Track</title><script src="https://sutro-cdn.domain-track.prod20.narvar.com/_next/static/app.js"></script></head><body><p>Tracking portal.</p>${pad237}</body></html>`;
  const bigAftership = `<!doctype html><html><head><title>Track</title></head><body><p>AfterShip order lookup.</p>${pad237}</body></html>`;
  assert.ok(bigKlaviyo.length >= 2_300_000, 'payload should be ~2.37 MB');

  // Warm up reactor once
  callCoreWasmRaw('manifest_extract_html', { mode: 'klaviyo_attentive_forms_html', baseUrl: 'https://www.getcasely.com/', extractorId: 'klaviyo-attentive-forms' }, '<html><body>warmup</body></html>');
  for (const [mode, extractorId, html] of [
    ['klaviyo_attentive_forms_html', 'klaviyo-attentive-forms', bigKlaviyo],
    ['recharge_bold_subscriptions_html', 'recharge-bold-subscriptions', bigRecharge],
    ['branded_tracking_pack_html', 'branded-tracking-pack', bigBranded],
    ['aftership_tracking_html', 'aftership-tracking-page', bigAftership],
  ] as const) {
    const t0 = performance.now();
    callCoreWasmRaw('manifest_extract_html', { mode, baseUrl: 'https://example.com/', extractorId }, html);
    const dt = performance.now() - t0;
    assert.ok(dt < 75, `${mode} on 2.37MB HTML took ${dt.toFixed(2)}ms (>= 75ms budget)`);
  }

  // 10. BikeReg ASP.NET date bounds + HTTP 200 Cloudflare / Anubis negative shells
  const brTwin = resolveSiteExtractorTwin('https://www.bikereg.com/api/search?name=Gravel');
  assert.ok(brTwin);
  for (const badDate of [
    '/Date(1751328000000+9999)/',
    '/Date(1751328000000-0499)/',
    '/Date(999999999999999)/',
    '/Date(-62135596800000)/',
    '/Date(-86400000)/',
    '/Date(2524608000000)/',
  ]) {
    const out = brTwin.formatTwin(JSON.stringify({ MatchingEvents: [{ EventId: 1, EventName: 'Gravel Race', EventDate: badDate }] }), 'https://www.bikereg.com/api/search?name=Gravel', noopHtmlToMd);
    assert.ok(out);
    assert.equal(out.records?.[0]?.eventDate, undefined, `invalid ASP.NET date ${badDate} must be omitted`);
  }

  const cf200 = classifyContentState({
    status: 200,
    url: 'https://protected.example.com/',
    title: 'Just a moment...',
    rawHtml: '<!doctype html><html><head><title>Just a moment...</title></head><body><p>Enable JavaScript and cookies to continue</p></body></html>',
    markdown: 'Enable JavaScript and cookies to continue',
  });
  assert.notEqual(cf200.state, 'active');

  const anubis45w = 'Making sure you&#39;re not a bot! Please wait while your browser solves a brief proof-of-work verification challenge before accessing this site. JavaScript is required to complete Anubis verification and proceed to the requested community repository page automatically.';
  const anubis200 = classifyContentState({
    status: 200,
    url: 'https://git.example.org/',
    title: "Making sure you're not a bot!",
    rawHtml: `<!doctype html><html><head><title>Making sure you&#39;re not a bot!</title><link rel="stylesheet" href="/.within.website/x/xess/xess.min.css"><script id="anubis_version" type="application/json">"v1.27.0"</script></head><body><p>${anubis45w}</p></body></html>`,
    markdown: anubis45w,
  });
  assert.notEqual(anubis200.state, 'active');

  // Formatter coverage for remaining B2 JSON/RSS formatters
  const rsTwin = resolveSiteExtractorTwin('https://runsignup.com/Rest/race/68640?format=json');
  assert.ok(rsTwin?.formatTwin('{"race":{"race_id":68640,"name":"Test 5K","next_date":"06/12/2027"}}', 'https://runsignup.com/Rest/race/68640?format=json', noopHtmlToMd)?.markdown.includes('Test 5K'));
  assert.equal(rsTwin?.formatTwin('{"error":{"error_msg":"not found"}}', 'https://runsignup.com/Rest/race/68640?format=json', noopHtmlToMd), null);

  const lemTwin = resolveSiteExtractorTwin('https://lemmy.world/post/123');
  assert.ok(lemTwin?.formatTwin('{"post_view":{"post":{"id":123,"name":"Hello Lemmy","body":"Post text"},"creator":{"name":"alice"},"community":{"name":"tech"},"counts":{"score":5,"comments":1}}}', 'https://lemmy.world/post/123', noopHtmlToMd)?.markdown.includes('Hello Lemmy'));
  assert.equal(lemTwin?.formatTwin('{"error":"couldnt_find_post"}', 'https://lemmy.world/post/123', noopHtmlToMd), null);

  const ptTwin = resolveSiteExtractorTwin('https://video.blender.org/w/v3kudnbEWnLVG5Fzormny6');
  assert.ok(ptTwin?.formatTwin('{"id":1,"name":"Blender Stream","duration":120,"channel":{"displayName":"Blender"}}', 'https://video.blender.org/w/v3kudnbEWnLVG5Fzormny6', noopHtmlToMd)?.markdown.includes('Blender Stream'));

  const fedTwin = resolveSiteExtractorTwin('https://misskey.io/notes/au4n1wud00cl0t3s');
  assert.ok(fedTwin?.formatTwin('{"id":"au4n1wud00cl0t3s","user":{"username":"bob","name":"Bob"},"text":"Hello Misskey"}', 'https://misskey.io/notes/au4n1wud00cl0t3s', noopHtmlToMd)?.markdown.includes('Hello Misskey'));

  const irRssTwin = resolveSiteExtractorTwin('https://ir.bowheadspecialty.com/news-events/press-releases/rss');
  assert.ok(irRssTwin?.formatTwin('<?xml version="1.0"?><rss version="2.0"><channel><title>IR</title><item><title>Q3 Results</title><link>https://ir.bowheadspecialty.com/news/1</link></item></channel></rss>', 'https://ir.bowheadspecialty.com/news-events/press-releases/rss', noopHtmlToMd)?.markdown.includes('Q3 Results'));

  const cnRssTwin = resolveSiteExtractorTwin('https://residence.prowly.com/rss');
  assert.ok(cnRssTwin?.formatTwin('<?xml version="1.0"?><rss version="2.0"><channel><title>News</title><item><title>Launch</title><link>https://residence.prowly.com/1</link></item></channel></rss>', 'https://residence.prowly.com/rss', noopHtmlToMd)?.markdown.includes('Launch'));

  const rebuyTwin = resolveSiteExtractorTwin('https://www.searchserverapi.com/getresults?apiKey=1Q7P8A7s4h&q=&output=json');
  assert.ok(rebuyTwin?.formatTwin('{"totalItems":1,"items":[{"product_id":"1","title":"Widget","price":"9.99"}]}', 'https://www.searchserverapi.com/getresults?apiKey=1Q7P8A7s4h&q=&output=json', noopHtmlToMd)?.markdown.includes('Widget'));
});
