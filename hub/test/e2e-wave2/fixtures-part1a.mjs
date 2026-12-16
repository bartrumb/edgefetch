// Complete offline fixtures and route-registration helpers for EdgeFetch Wave 2
// Part 1 Adapters #1-#100 (Wave 2A multipliers + Wave 2B Tier 1 + Wave 2C Tier 2 first half).
// Kept strictly under hub/test/e2e-wave2/ (disjoint from hub/src/ and internal/).

function escapeHtml(value) {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;');
}

function escapeXml(value) {
  return String(value ?? '')
    .replace(/&/g, '&amp;')
    .replace(/</g, '&lt;')
    .replace(/>/g, '&gt;')
    .replace(/"/g, '&quot;')
    .replace(/'/g, '&apos;');
}

/**
 * Generates a distinct valid PSL hostname for avoiding AgentHubDO 2s per-host stalls.
 */
export function uniqueHost(slug, suffix = '') {
  const cleanSlug = String(slug || 'adapter')
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 40) || 'adapter';
  const cleanSuffix = String(suffix ?? '')
    .toLowerCase()
    .replace(/[^a-z0-9-]+/g, '-')
    .replace(/^-+|-+$/g, '')
    .slice(0, 20);
  const label = cleanSuffix ? `${cleanSlug}-${cleanSuffix}` : cleanSlug;
  return `${label.slice(0, 63).replace(/-+$/g, '')}.example.com`;
}

/**
 * Builds an HTML document with optional JSON-LD structured data, meta tags, and body markup.
 */
export function buildHtmlWithJsonLd({
  title,
  description = '',
  url = '',
  jsonLd = null,
  bodyHtml = '',
  metaTags = {},
  headExtras = '',
  lang = 'en',
}) {
  const metaLines = [];
  if (description) {
    metaLines.push(`<meta name="description" content="${escapeHtml(description)}">`);
  }
  if (url) {
    metaLines.push(`<link rel="canonical" href="${escapeHtml(url)}">`);
  }
  for (const [name, content] of Object.entries(metaTags || {})) {
    metaLines.push(`<meta name="${escapeHtml(name)}" content="${escapeHtml(content)}">`);
  }
  const ldScript = jsonLd
    ? `<script type="application/ld+json">${JSON.stringify(jsonLd)}</script>`
    : '';
  return `<!doctype html>
<html lang="${escapeHtml(lang)}">
<head>
  <meta charset="utf-8">
  <title>${escapeHtml(title)}</title>
  ${metaLines.join('\n  ')}
  ${ldScript}
  ${headExtras}
</head>
<body>
  <main>
    <h1>${escapeHtml(title)}</h1>
    ${description ? `<p class="lead">${escapeHtml(description)}</p>` : ''}
    ${bodyHtml}
  </main>
</body>
</html>`;
}

/**
 * Builds an HTML page containing SSR hydration JSON (e.g. __NEXT_DATA__, __INITIAL_STATE__, wix-warmup-data).
 */
export function buildHydrationHtml({
  title,
  url = '',
  hydrationVar = '__INITIAL_STATE__',
  hydrationData = {},
  scriptId = '',
  jsonLd = null,
  bodyHtml = '',
  headExtras = '',
  metaTags = {},
}) {
  const safeJson = JSON.stringify(hydrationData).replace(/</g, '\\u003c');
  const hydrationBlock =
    hydrationVar === '__NEXT_DATA__' || scriptId
      ? `<script id="${escapeHtml(scriptId || '__NEXT_DATA__')}" type="application/json">${safeJson}</script>`
      : `<script>window.${hydrationVar} = ${safeJson};</script>`;
  return buildHtmlWithJsonLd({
    title,
    url,
    jsonLd,
    bodyHtml,
    metaTags,
    headExtras: `${hydrationBlock}\n  ${headExtras}`,
  });
}

/**
 * Builds an HTML fallback page that also embeds a front-end publishable/page-key configuration
 * used by default when allowPageKeyTwins is omitted/true (when false, HTML/JSON-LD content is extracted).
 */
export function buildPageKeyHtml({
  title,
  url = '',
  provider,
  appId = '',
  apiKey = '',
  endpoint = '',
  extraConfig = {},
  jsonLd = null,
  bodyHtml = '',
  headExtras = '',
  metaTags = {},
}) {
  const config = {
    provider,
    appId,
    apiKey,
    endpoint,
    ...extraConfig,
  };
  const combinedHeadExtras = `<script id="page-key-config" type="application/json">${JSON.stringify(config)}</script>
  <script>window.__EDGE_PAGE_KEY__ = ${JSON.stringify(config)};</script>${headExtras ? `\n  ${headExtras}` : ''}`;
  return buildHtmlWithJsonLd({
    title,
    url,
    jsonLd,
    bodyHtml,
    headExtras: combinedHeadExtras,
    metaTags,
  });
}

/**
 * Builds a deterministic RFC 9309 robots.txt payload.
 */
export function buildRobotsTxt({
  userAgent = '*',
  allow = ['/'],
  disallow = [],
  crawlDelay = null,
  sitemaps = [],
} = {}) {
  const lines = [`User-agent: ${userAgent}`];
  for (const p of disallow) lines.push(`Disallow: ${p}`);
  for (const p of allow) lines.push(`Allow: ${p}`);
  if (crawlDelay !== null && crawlDelay !== undefined) {
    lines.push(`Crawl-delay: ${crawlDelay}`);
  }
  for (const sm of sitemaps) {
    lines.push(`Sitemap: ${sm}`);
  }
  return `${lines.join('\n')}\n`;
}

/**
 * Builds an XML feed payload (RSS, Atom, Google Merchant Center RSS, Sitemap XML, or KML).
 */
export function buildXmlFeed({
  format = 'rss',
  title = 'Feed',
  link = 'https://feed.example.com/',
  items = [],
} = {}) {
  if (format === 'kml') {
    const placemarks = items
      .map(
        (it) => `<Placemark>
    <name>${escapeXml(it.title || it.name)}</name>
    <description>${escapeXml(it.description || '')}</description>
    <Point><coordinates>${escapeXml(it.coordinates || '-105.2705,40.0150,0')}</coordinates></Point>
  </Placemark>`,
      )
      .join('\n  ');
    return `<?xml version="1.0" encoding="UTF-8"?>
<kml xmlns="http://www.opengis.net/kml/2.2">
<Document>
  <name>${escapeXml(title)}</name>
  ${placemarks}
</Document>
</kml>`;
  }

  if (format === 'sitemap') {
    const urls = items
      .map(
        (it) => `<url>
    <loc>${escapeXml(it.link || it.url)}</loc>
    <lastmod>${escapeXml(it.updated || '2026-11-01T00:00:00Z')}</lastmod>
  </url>`,
      )
      .join('\n  ');
    return `<?xml version="1.0" encoding="UTF-8"?>
<urlset xmlns="http://www.sitemaps.org/schemas/sitemap/0.9">
  ${urls}
</urlset>`;
  }

  if (format === 'atom') {
    const entries = items
      .map(
        (it, idx) => `<entry>
    <id>${escapeXml(it.id || `${link}#item-${idx + 1}`)}</id>
    <title>${escapeXml(it.title)}</title>
    <link href="${escapeXml(it.link || link)}"/>
    <updated>${escapeXml(it.updated || '2026-11-01T00:00:00Z')}</updated>
    <summary>${escapeXml(it.description || it.summary || '')}</summary>
  </entry>`,
      )
      .join('\n  ');
    return `<?xml version="1.0" encoding="UTF-8"?>
<feed xmlns="http://www.w3.org/2005/Atom">
  <title>${escapeXml(title)}</title>
  <link href="${escapeXml(link)}"/>
  <updated>2026-11-01T00:00:00Z</updated>
  ${entries}
</feed>`;
  }

  if (format === 'gmc') {
    const entries = items
      .map(
        (it, idx) => `<item>
    <g:id>${escapeXml(it.id || `SKU-${idx + 1}`)}</g:id>
    <g:title>${escapeXml(it.title)}</g:title>
    <g:description>${escapeXml(it.description || '')}</g:description>
    <g:link>${escapeXml(it.link || link)}</g:link>
    <g:price>${escapeXml(it.price || '49.99 USD')}</g:price>
    <g:availability>${escapeXml(it.availability || 'in_stock')}</g:availability>
    <g:brand>${escapeXml(it.brand || 'EdgeGear')}</g:brand>
  </item>`,
      )
      .join('\n  ');
    return `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:g="http://base.google.com/ns/1.0">
<channel>
  <title>${escapeXml(title)}</title>
  <link>${escapeXml(link)}</link>
  ${entries}
</channel>
</rss>`;
  }

  const rssItems = items
    .map(
      (it) => `<item>
    <title>${escapeXml(it.title)}</title>
    <link>${escapeXml(it.link || link)}</link>
    <description>${escapeXml(it.description || '')}</description>
    <pubDate>${escapeXml(it.pubDate || 'Sun, 01 Nov 2026 12:00:00 GMT')}</pubDate>
  </item>`,
    )
    .join('\n  ');
  return `<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0">
<channel>
  <title>${escapeXml(title)}</title>
  <link>${escapeXml(link)}</link>
  <description>${escapeXml(title)} RSS Feed</description>
  ${rssItems}
</channel>
</rss>`;
}

/**
 * Registers a fixture's robots.txt, HTML entryUrl, twinUrl, and optional disallowed/banned routes on a router.
 */
export function registerAdapterFixture(router, fixture, options = {}) {
  if (!router || !fixture) {
    throw new Error('registerAdapterFixture requires (router, fixture)');
  }

  const hosts = new Set();
  if (fixture.host) hosts.add(fixture.host.toLowerCase());
  if (fixture.entryUrl) {
    try {
      hosts.add(new URL(fixture.entryUrl).hostname.toLowerCase());
    } catch {
      // ignore invalid URL
    }
  }
  if (fixture.twinUrl) {
    try {
      hosts.add(new URL(fixture.twinUrl).hostname.toLowerCase());
    } catch {
      // ignore invalid URL
    }
  }

  const robotsTxt = options.robotsTxt ?? fixture.robotsTxt ?? buildRobotsTxt();
  for (const host of hosts) {
    router.setRobots(host, robotsTxt);
  }

  if (fixture.entryUrl && ((fixture.entryBody !== undefined && fixture.entryBody !== null) || fixture.htmlBody)) {
    const entryObj = new URL(fixture.entryUrl);
    const matchesEntry = (urlObj) => {
      if (
        urlObj.hostname.toLowerCase() !== entryObj.hostname.toLowerCase() ||
        urlObj.pathname !== entryObj.pathname
      ) {
        return false;
      }
      for (const [k, v] of entryObj.searchParams.entries()) {
        if (urlObj.searchParams.get(k) !== v) return false;
      }
      return true;
    };

    if (fixture.entryBody !== undefined && fixture.entryBody !== null) {
      const entryBodyString =
        typeof fixture.entryBody === 'string'
          ? fixture.entryBody
          : JSON.stringify(fixture.entryBody);
      const entryContentType = fixture.entryContentType || 'application/json; charset=utf-8';
      const entryStatus = options.entryStatus ?? fixture.entryStatus ?? 200;
      router.route(
        matchesEntry,
        () => ({
          status: entryStatus,
          headers: {
            'content-type': entryContentType,
            ...(options.entryHeaders ?? {}),
          },
          body: entryBodyString,
        }),
      );
    } else {
      router.html(
        matchesEntry,
        fixture.htmlBody,
        { headers: options.entryHeaders ?? {} },
      );
    }
  }

  if (fixture.twinUrl && fixture.twinBody !== null && fixture.twinBody !== undefined) {
    const twinObj = new URL(fixture.twinUrl);
    const bodyString =
      typeof fixture.twinBody === 'string'
        ? fixture.twinBody
        : JSON.stringify(fixture.twinBody);
    const contentType = fixture.twinContentType || 'application/json; charset=utf-8';
    const twinStatus = options.twinStatus ?? fixture.twinStatus ?? 200;

    router.route(
      (urlObj) => {
        if (
          urlObj.hostname.toLowerCase() !== twinObj.hostname.toLowerCase() ||
          urlObj.pathname !== twinObj.pathname
        ) {
          return false;
        }
        for (const [k, v] of twinObj.searchParams.entries()) {
          if (urlObj.searchParams.get(k) !== v) return false;
        }
        return true;
      },
      (urlObj, req) => {
        if (typeof options.onTwinRequest === 'function') {
          const override = options.onTwinRequest(urlObj, req, fixture);
          if (override) return override;
        }
        return {
          status: twinStatus,
          headers: {
            'content-type': contentType,
            ...(options.twinHeaders ?? {}),
          },
          body: bodyString,
        };
      },
    );
  }

  if (Array.isArray(fixture.disallowedPaths) && fixture.host) {
    for (const p of fixture.disallowedPaths) {
      router.route(
        (urlObj) =>
          urlObj.hostname.toLowerCase() === fixture.host.toLowerCase() &&
          urlObj.pathname.startsWith(p),
        () => ({
          status: 403,
          headers: { 'content-type': 'application/json; charset=utf-8' },
          body: JSON.stringify({ error: 'disallowed_by_robots', path: p }),
        }),
      );
    }
  }

  if (Array.isArray(fixture.bannedEndpoints) && fixture.host) {
    for (const p of fixture.bannedEndpoints) {
      router.route(
        (urlObj) =>
          urlObj.hostname.toLowerCase() === fixture.host.toLowerCase() &&
          urlObj.pathname.startsWith(p),
        () => ({
          status: 451,
          headers: { 'content-type': 'application/json; charset=utf-8' },
          body: JSON.stringify({ error: 'forbidden_unofficial_endpoint', path: p }),
        }),
      );
    }
  }

  return router;
}

export function registerAdapterCatalog(router, fixtures, options = {}) {
  for (const fixture of fixtures) {
    registerAdapterFixture(router, fixture, options);
  }
  return router;
}

function makeCommerceFixture({
  num,
  slug,
  wave,
  authMode,
  host,
  entryUrl,
  twinUrl = null,
  productTitle,
  sku,
  price,
  brand,
  description,
  htmlMode = 'jsonld',
  hydrationVar = '__INITIAL_STATE__',
  scriptId = '',
  hydrationData = null,
  pageKeyConfig = null,
  headExtras = '',
  metaTags = {},
  bodyExtras = '',
  twinBody = null,
  twinContentType = 'application/json; charset=utf-8',
  twinTokens = [],
  guardrailNotes,
}) {
  const jsonLd = {
    '@context': 'https://schema.org',
    '@type': 'Product',
    name: productTitle,
    sku,
    brand: { '@type': 'Brand', name: brand },
    description,
    offers: {
      '@type': 'Offer',
      price,
      priceCurrency: 'USD',
      availability: 'https://schema.org/InStock',
    },
  };
  const bodyHtml = `<article class="product-card" data-sku="${escapeHtml(sku)}">
    <p class="brand">${escapeHtml(brand)}</p>
    <p class="price">$${escapeHtml(price)}</p>
    <p class="description">${escapeHtml(description)}</p>
    ${bodyExtras}
  </article>`;

  let htmlBody;
  if (htmlMode === 'page-key') {
    htmlBody = buildPageKeyHtml({
      title: productTitle,
      url: entryUrl,
      provider: slug,
      ...(pageKeyConfig || {}),
      jsonLd,
      bodyHtml,
      headExtras,
      metaTags,
    });
  } else if (htmlMode === 'hydration') {
    htmlBody = buildHydrationHtml({
      title: productTitle,
      url: entryUrl,
      hydrationVar,
      scriptId,
      hydrationData: hydrationData || { product: { name: productTitle, sku, price, brand } },
      jsonLd,
      bodyHtml,
      headExtras,
      metaTags,
    });
  } else {
    htmlBody = buildHtmlWithJsonLd({
      title: productTitle,
      description,
      url: entryUrl,
      jsonLd,
      bodyHtml,
      headExtras,
      metaTags,
    });
  }

  return {
    id: slug,
    num,
    slug,
    wave,
    category: 'A. Commerce (U)',
    authMode,
    host,
    entryUrl,
    twinUrl,
    htmlBody,
    twinBody,
    twinContentType: twinUrl ? twinContentType : null,
    robotsTxt: buildRobotsTxt(),
    expectedTokens: [productTitle, sku, brand, ...twinTokens],
    expectedFallbackTokens: [productTitle, sku, brand],
    expectedTwinTokens: twinTokens.length > 0 ? [productTitle, ...twinTokens] : [productTitle, sku],
    expectedFields: { title: productTitle, sku, price, brand },
    isPageKey: authMode === 'page-key',
    guardrailNotes,
  };
}

function makeSearchFixture({
  num,
  slug,
  wave,
  authMode,
  host,
  entryUrl,
  twinUrl,
  query,
  provider,
  appId,
  apiKey,
  resultTitle,
  resultSku,
  twinMarker,
  headExtras = '',
  bodyExtras = '',
  twinBody = null,
  guardrailNotes,
}) {
  const jsonLd = {
    '@context': 'https://schema.org',
    '@type': 'SearchResultsPage',
    name: `Search results for ${query}`,
    mainEntity: {
      '@type': 'ItemList',
      itemListElement: [
        { '@type': 'ListItem', position: 1, name: resultTitle, url: `${entryUrl.split('?')[0]}?sku=${resultSku}` },
      ],
    },
  };
  const bodyHtml = `<section class="search-results" data-query="${escapeHtml(query)}">
    <p class="search-summary">Showing ${escapeHtml(query)} reviews and product listings for ${escapeHtml(resultTitle)}.</p>
    <div class="search-hit" data-sku="${escapeHtml(resultSku)}">
      <h2>${escapeHtml(resultTitle)}</h2>
      <span class="sku">${escapeHtml(resultSku)}</span>
    </div>
    ${bodyExtras}
  </section>`;

  const htmlBody =
    authMode === 'page-key'
      ? buildPageKeyHtml({
          title: `Search: ${query}`,
          url: entryUrl,
          provider,
          appId,
          apiKey,
          endpoint: twinUrl,
          jsonLd,
          bodyHtml,
          headExtras,
        })
      : buildHtmlWithJsonLd({
          title: `Search: ${query}`,
          description: `On-site search results for ${query}`,
          url: entryUrl,
          jsonLd,
          bodyHtml,
          headExtras,
        });

  return {
    id: slug,
    num,
    slug,
    wave,
    category: 'B. On-Site Search (U)',
    authMode,
    host,
    entryUrl,
    twinUrl,
    htmlBody,
    twinBody: twinBody || {
      query,
      provider,
      twinMarker,
      hits: [
        {
          objectID: resultSku,
          title: resultTitle,
          sku: resultSku,
          price: 189.0,
          inStock: true,
        },
      ],
      nbHits: 1,
    },
    twinContentType: 'application/json; charset=utf-8',
    robotsTxt: buildRobotsTxt(),
    expectedTokens: [resultTitle, resultSku, twinMarker],
    expectedFallbackTokens: [resultTitle, resultSku],
    expectedTwinTokens: [resultTitle, resultSku, twinMarker],
    expectedFields: { query, totalHits: 1, topResult: resultTitle, sku: resultSku },
    isPageKey: authMode === 'page-key',
    guardrailNotes,
  };
}

function makeReviewsFixture({
  num,
  slug,
  wave,
  authMode,
  host,
  entryUrl,
  twinUrl = null,
  productName,
  reviewAuthor,
  reviewBody,
  rating = 5,
  twinMarker = '',
  pageKeyConfig = null,
  hydrationData = null,
  headExtras = '',
  bodyExtras = '',
  entryBody = null,
  twinBody = null,
  guardrailNotes,
}) {
  const jsonLd = {
    '@context': 'https://schema.org',
    '@type': 'Product',
    name: productName,
    aggregateRating: { '@type': 'AggregateRating', ratingValue: String(rating), reviewCount: '1' },
    review: [
      {
        '@type': 'Review',
        author: { '@type': 'Person', name: reviewAuthor },
        reviewRating: { '@type': 'Rating', ratingValue: String(rating) },
        reviewBody,
      },
    ],
  };
  const bodyHtml = `<section class="reviews-widget">
    <h2>Customer Reviews for ${escapeHtml(productName)}</h2>
    <article class="review"><strong>${escapeHtml(reviewAuthor)}</strong>: ${escapeHtml(reviewBody)}</article>
    ${bodyExtras}
  </section>`;

  let htmlBody;
  if (authMode === 'page-key') {
    htmlBody = buildPageKeyHtml({
      title: `${productName} Reviews`,
      url: entryUrl,
      provider: slug,
      ...(pageKeyConfig || {}),
      endpoint: twinUrl || '',
      jsonLd,
      bodyHtml,
      headExtras,
    });
  } else if (hydrationData) {
    htmlBody = buildHydrationHtml({
      title: `${productName} Reviews`,
      url: entryUrl,
      hydrationVar: '__NEXT_DATA__',
      scriptId: '__NEXT_DATA__',
      hydrationData,
      jsonLd,
      bodyHtml,
      headExtras,
    });
  } else {
    htmlBody = buildHtmlWithJsonLd({
      title: `${productName} Reviews`,
      description: reviewBody,
      url: entryUrl,
      jsonLd,
      bodyHtml,
      headExtras,
    });
  }

  return {
    id: slug,
    num,
    slug,
    wave,
    category: 'C. Product Reviews (U)',
    authMode,
    host,
    entryUrl,
    twinUrl,
    htmlBody,
    ...(entryBody !== null ? { entryBody } : {}),
    twinBody: twinUrl
      ? (twinBody || {
          productName,
          twinMarker,
          averageRating: rating,
          reviews: [{ id: `rev-${num}`, author: reviewAuthor, rating, text: reviewBody }],
        })
      : null,
    twinContentType: twinUrl ? 'application/json; charset=utf-8' : null,
    robotsTxt: buildRobotsTxt(),
    expectedTokens: twinMarker ? [productName, reviewAuthor, twinMarker] : [productName, reviewAuthor],
    expectedFallbackTokens: [productName, reviewAuthor],
    expectedTwinTokens: twinMarker ? [productName, reviewAuthor, twinMarker] : [productName, reviewAuthor],
    expectedFields: { productName, rating, reviewCount: 1, author: reviewAuthor },
    isPageKey: authMode === 'page-key',
    guardrailNotes,
  };
}

function makeLocatorFixture({
  num,
  slug,
  wave,
  authMode,
  host,
  entryUrl,
  twinUrl,
  storeName,
  city,
  state,
  postalCode,
  twinMarker,
  pageKeyConfig = null,
  isKml = false,
  headExtras = '',
  bodyExtras = '',
  twinBody = null,
  guardrailNotes,
}) {
  const jsonLd = {
    '@context': 'https://schema.org',
    '@type': 'LocalBusiness',
    name: storeName,
    address: {
      '@type': 'PostalAddress',
      addressLocality: city,
      addressRegion: state,
      postalCode,
      addressCountry: 'US',
    },
  };
  const bodyHtml = `<section class="dealer-locator">
    <div class="store-card"><h2>${escapeHtml(storeName)}</h2><p>${escapeHtml(city)}, ${escapeHtml(state)} ${escapeHtml(postalCode)}</p></div>
    ${bodyExtras}
  </section>`;

  const htmlBody =
    authMode === 'page-key'
      ? buildPageKeyHtml({
          title: `Dealer Locator — ${storeName}`,
          url: entryUrl,
          provider: slug,
          ...(pageKeyConfig || {}),
          endpoint: twinUrl,
          jsonLd,
          bodyHtml,
          headExtras,
        })
      : buildHtmlWithJsonLd({
          title: `Dealer Locator — ${storeName}`,
          description: `${storeName} in ${city}, ${state}`,
          url: entryUrl,
          jsonLd,
          bodyHtml,
          headExtras,
        });

  const resolvedTwinBody = twinBody || (isKml
    ? buildXmlFeed({
        format: 'kml',
        title: storeName,
        items: [{ name: storeName, description: `${city}, ${state} ${postalCode} (${twinMarker})`, coordinates: '-105.2705,40.0150,0' }],
      })
    : {
        twinMarker,
        locations: [
          {
            id: `loc-${num}`,
            name: storeName,
            address: `100 Main St (${twinMarker})`,
            city,
            state,
            postalCode,
            country: 'US',
          },
        ],
      });

  return {
    id: slug,
    num,
    slug,
    wave,
    category: 'D. Dealer Locators (U)',
    authMode,
    host,
    entryUrl,
    twinUrl,
    htmlBody,
    twinBody: resolvedTwinBody,
    twinContentType: isKml ? 'application/vnd.google-earth.kml+xml; charset=utf-8' : 'application/json; charset=utf-8',
    robotsTxt: buildRobotsTxt(),
    expectedTokens: [storeName, city, twinMarker],
    expectedFallbackTokens: [storeName, city, postalCode],
    expectedTwinTokens: [storeName, city, twinMarker],
    expectedFields: { storeName, city, state, postalCode },
    isPageKey: authMode === 'page-key',
    guardrailNotes,
  };
}

function makeKbOrCommunityFixture({
  num,
  slug,
  wave,
  category,
  authMode,
  host,
  entryUrl,
  twinUrl = null,
  articleTitle,
  author,
  bodySummary,
  twinMarker = '',
  headExtras = '',
  bodyHtmlOverride = null,
  twinBody = null,
  guardrailNotes,
}) {
  const jsonLd = {
    '@context': 'https://schema.org',
    '@type': 'Article',
    headline: articleTitle,
    author: { '@type': 'Person', name: author },
    datePublished: '2026-10-15T12:00:00Z',
    description: bodySummary,
  };
  const bodyHtml = bodyHtmlOverride || `<article class="kb-article">
    <p class="author">By ${escapeHtml(author)}</p>
    <div class="article-body"><p>${escapeHtml(bodySummary)}</p></div>
  </article>`;

  const htmlBody = buildHtmlWithJsonLd({
    title: articleTitle,
    description: bodySummary,
    url: entryUrl,
    jsonLd,
    bodyHtml,
    headExtras,
  });

  return {
    id: slug,
    num,
    slug,
    wave,
    category,
    authMode,
    host,
    entryUrl,
    twinUrl,
    htmlBody,
    twinBody: twinUrl
      ? (twinBody || {
          id: `doc-${num}`,
          title: articleTitle,
          author,
          summary: bodySummary,
          twinMarker,
        })
      : null,
    twinContentType: twinUrl ? 'application/json; charset=utf-8' : null,
    robotsTxt: buildRobotsTxt(),
    expectedTokens: twinMarker ? [articleTitle, author, twinMarker] : [articleTitle, author],
    expectedFields: { title: articleTitle, author, summary: bodySummary },
    isPageKey: false,
    guardrailNotes,
  };
}

function makeApiOrGovFixture({
  num,
  slug,
  wave = '2C',
  category,
  authMode,
  host,
  entryUrl,
  twinUrl = null,
  title,
  summary,
  recordId,
  twinPayload = null,
  twinContentType = 'application/json; charset=utf-8',
  robotsTxt = null,
  headExtras = '',
  metaTags = {},
  bodyHtmlOverride = null,
  entryBody = null,
  entryContentType = 'application/json; charset=utf-8',
  extra = {},
  guardrailNotes,
}) {
  const jsonLd = {
    '@context': 'https://schema.org',
    '@type': 'Dataset',
    name: title,
    identifier: recordId,
    description: summary,
  };
  const htmlBody = buildHtmlWithJsonLd({
    title,
    description: summary,
    url: entryUrl,
    jsonLd,
    metaTags,
    headExtras,
    bodyHtml: bodyHtmlOverride || `<section data-record-id="${escapeHtml(recordId)}"><p>${escapeHtml(summary)}</p></section>`,
  });

  const resolvedTwin =
    twinPayload ??
    (twinUrl
      ? {
          id: recordId,
          title,
          summary,
          source: slug,
          updatedAt: '2026-11-01T00:00:00Z',
        }
      : null);

  return {
    id: slug,
    num,
    slug,
    wave,
    category,
    authMode,
    host,
    entryUrl,
    twinUrl,
    htmlBody,
    ...(entryBody !== null ? { entryBody, entryContentType } : {}),
    twinBody: resolvedTwin,
    twinContentType: twinUrl ? twinContentType : null,
    robotsTxt: robotsTxt ?? buildRobotsTxt(),
    expectedTokens: [title, recordId],
    expectedFields: { id: recordId, title, summary },
    isPageKey: false,
    isApiDataGov: authMode === 'key: api.data.gov',
    isDetectOnly: authMode === 'detect-only' || authMode === 'detect + JSON-LD only',
    guardrailNotes,
    ...extra,
  };
}

export const FIXTURES_1_TO_100 = [
  // ========================
  // A. Commerce (U) #1-#15
  // ========================
  makeCommerceFixture({
    num: 1,
    slug: 'vtex',
    wave: '2A',
    authMode: 'pub',
    host: 'vtex-1.example.com',
    entryUrl: 'https://vtex-1.example.com/alpine-carbon-gravel/p',
    twinUrl: 'https://vtex-1.example.com/api/catalog_system/pub/products/search?fq=productId:1001',
    productTitle: 'Alpine Carbon Gravel Bike',
    sku: 'VTEX-1001',
    price: '2899.00',
    brand: 'AlpineWorks',
    description: 'Full-carbon gravel frameset with 1x12 drivetrain.',
    headExtras: '<script src="https://vtex-1.example.com/_v/vtexassets.com/runtime.js"></script>',
    bodyExtras: '<script>window.__RUNTIME__ = {"productId":"1001"};</script>',
    twinBody: [
      {
        productId: '1001',
        productName: 'Alpine Carbon Gravel Bike',
        brand: 'AlpineWorks',
        items: [{ itemId: 'VTEX-1001', sellers: [{ commertialOffer: { Price: 2899.0, AvailableQuantity: 7 } }] }],
      },
    ],
    twinTokens: ['VTEX-1001', 'AlpineWorks'],
    guardrailNotes: 'Wave 2A universal VTEX storefront multiplier via catalog_system pub search JSON.',
  }),
  makeCommerceFixture({
    num: 2,
    slug: 'sap-commerce-occ',
    wave: '2A',
    authMode: 'pub',
    host: 'sap-occ-2.example.com',
    entryUrl: 'https://sap-occ-2.example.com/us/en/p/SAP-2002',
    twinUrl: 'https://sap-occ-2.example.com/occ/v2/electronics/products/SAP-2002?fields=FULL',
    productTitle: 'Industrial Torque Wrench Pro',
    sku: 'SAP-2002',
    price: '349.50',
    brand: 'PrecisionMech',
    description: 'Calibrated digital torque wrench with USB-C telemetry.',
    bodyExtras: '<cx-storefront data-occ-backend-base-url="https://sap-occ-2.example.com"></cx-storefront>',
    twinBody: {
      code: 'SAP-2002',
      name: 'Industrial Torque Wrench Pro',
      manufacturer: 'PrecisionMech',
      price: { value: 349.5, currencyIso: 'USD' },
      stock: { stockLevelStatus: 'inStock' },
    },
    twinTokens: ['SAP-2002', 'PrecisionMech'],
    guardrailNotes: 'Wave 2A universal SAP Commerce Cloud OCC v2 product twin.',
  }),
  makeCommerceFixture({
    num: 3,
    slug: 'oracle-commerce',
    wave: '2A',
    authMode: 'pub',
    host: 'oracle-occ-3.example.com',
    entryUrl: 'https://oracle-occ-3.example.com/product/OCC-3003',
    twinUrl: 'https://oracle-occ-3.example.com/ccstore/v1/products/OCC-3003',
    productTitle: 'Modular Server Rack Cabinet 42U',
    sku: 'OCC-3003',
    price: '1240.00',
    brand: 'RackVault',
    description: 'Perforated steel 42U server cabinet with dual PDU rails.',
    headExtras: '<script src="/ccstoreui/v1/oracle-commerce.js"></script>',
    twinBody: {
      id: 'OCC-3003',
      displayName: 'Modular Server Rack Cabinet 42U',
      brand: 'RackVault',
      listPrice: 1240.0,
      salePrice: 1240.0,
    },
    twinTokens: ['OCC-3003', 'RackVault'],
    guardrailNotes: 'Wave 2A universal Oracle Commerce Cloud ccstore/v1 JSON twin.',
  }),
  makeCommerceFixture({
    num: 4,
    slug: 'hcl-websphere-commerce',
    wave: '2A',
    authMode: 'pub',
    host: 'hcl-wcs-4.example.com',
    entryUrl: 'https://hcl-wcs-4.example.com/shop/en/store/p/WCS-4004',
    twinUrl: 'https://hcl-wcs-4.example.com/wcs/resources/store/10151/productview/byPartNumber/WCS-4004',
    productTitle: 'Heavy Duty Hydraulic Floor Jack',
    sku: 'WCS-4004',
    price: '219.99',
    brand: 'ShopLift',
    description: '3-ton low-profile rapid-pump hydraulic garage jack.',
    headExtras: '<script src="/wcsstore/Store/javascript/wc.js"></script><script>var WCParamJS = {storeId:"10151",partNumber:"WCS-4004"};</script>',
    twinBody: {
      catalogEntryView: [
        {
          partNumber: 'WCS-4004',
          name: 'Heavy Duty Hydraulic Floor Jack',
          manufacturer: 'ShopLift',
          price: [{ value: '219.99', currency: 'USD' }],
        },
      ],
    },
    twinTokens: ['WCS-4004', 'ShopLift'],
    guardrailNotes: 'Wave 2A universal HCL/WebSphere Commerce REST productview twin.',
  }),
  makeCommerceFixture({
    num: 5,
    slug: 'lightspeed-ecom',
    wave: '2A',
    authMode: 'pub',
    host: 'lightspeed-5.example.com',
    entryUrl: 'https://lightspeed-5.example.com/merino-thermal-jersey.html',
    twinUrl: 'https://lightspeed-5.example.com/merino-thermal-jersey.html?format=json',
    productTitle: 'Merino Thermal Cycling Jersey',
    sku: 'LS-5005',
    price: '165.00',
    brand: 'NorthTrail',
    description: '260gsm Australian merino wool cold-weather cycling jersey.',
    headExtras: '<link rel="preconnect" href="https://cdn.shoplightspeed.com">',
    twinBody: {
      product: {
        id: 5005,
        code: 'LS-5005',
        title: 'Merino Thermal Cycling Jersey',
        brand: { title: 'NorthTrail' },
        price: { price: 165.0, price_incl: 165.0 },
      },
    },
    twinTokens: ['LS-5005', 'NorthTrail'],
    guardrailNotes: 'Wave 2A Lightspeed eCom C-Series ?format=json multiplier.',
  }),
  makeCommerceFixture({
    num: 6,
    slug: 'ecwid',
    wave: '2B',
    authMode: 'page-key',
    host: 'ecwid-6.example.com',
    entryUrl: 'https://ecwid-6.example.com/products/handcrafted-pour-over-kettle',
    twinUrl: 'https://ecwid-6.example.com/api/v3/990066/products/6006?token=public_ecwid_demo_6',
    productTitle: 'Handcrafted Gooseneck Pour-Over Kettle',
    sku: 'ECW-6006',
    price: '84.00',
    brand: 'RoastCraft',
    description: 'Precision stainless gooseneck kettle with built-in thermometer.',
    htmlMode: 'page-key',
    bodyExtras: '<div class="ecwid-productBrowser"></div>',
    pageKeyConfig: {
      appId: '990066',
      apiKey: 'public_ecwid_demo_6',
      endpoint: 'https://ecwid-6.example.com/api/v3/990066/products/6006?token=public_ecwid_demo_6',
    },
    twinBody: {
      id: 6006,
      sku: 'ECW-6006',
      name: 'Handcrafted Gooseneck Pour-Over Kettle',
      price: 84.0,
      currency: 'USD',
      inStock: true,
      description: 'Precision stainless gooseneck kettle with built-in thermometer.',
      combinations: [
        {
          id: 60061,
          sku: 'ECW-6006',
          price: 84.0,
          inStock: true,
          options: [{ name: 'Edition', value: 'ECWID_PAGE_KEY_TWIN_6' }],
        },
      ],
    },
    twinTokens: ['ECWID_PAGE_KEY_TWIN_6'],
    guardrailNotes: 'Gated by allowPageKeyTwins; defaults ON and falls back cleanly to HTML/JSON-LD when false.',
  }),
  makeCommerceFixture({
    num: 7,
    slug: 'big-cartel',
    wave: '2B',
    authMode: 'pub',
    host: 'store7.bigcartel.com',
    entryUrl: 'https://store7.bigcartel.com/product/screenprinted-national-parks-poster',
    twinUrl: 'https://store7.bigcartel.com/product/screenprinted-national-parks-poster.js',
    productTitle: 'Screenprinted National Parks Poster',
    sku: 'BC-7007',
    price: '45.00',
    brand: 'MesaPress',
    description: 'Four-color hand-pulled silkscreen poster on archival cotton stock.',
    metaTags: { generator: 'Big Cartel' },
    twinBody: {
      id: 7007,
      name: 'Screenprinted National Parks Poster',
      permalink: 'screenprinted-national-parks-poster',
      price: 45.0,
      status: 'active',
      options: [{ id: 1, name: '18x24 Framed', price: 45.0 }],
    },
    twinTokens: ['screenprinted-national-parks-poster'],
    guardrailNotes: 'Big Cartel universal /products.json and /product/<slug>.js public JSON twin.',
  }),
  makeCommerceFixture({
    num: 8,
    slug: 'wix-stores',
    wave: '2B',
    authMode: 'html',
    host: 'wix-8.example.com',
    entryUrl: 'https://wix-8.example.com/product-page/ceramic-espresso-cup-set',
    productTitle: 'Ceramic Espresso Cup Set',
    sku: 'WIX-8008',
    price: '54.00',
    brand: 'KilnHouse',
    description: 'Speckled stoneware demitasse cups glazed in satin sage.',
    htmlMode: 'hydration',
    hydrationVar: 'wix-warmup-data',
    scriptId: 'wix-warmup-data',
    hydrationData: {
      appsWarmupData: {
        '1380b703-ce81-ff05-f115-39571d94dfcd': {
          wixStoresComp: {
            catalog: {
              product: {
                id: 'WIX-8008',
                name: 'Ceramic Espresso Cup Set',
                price: 54.0,
                currency: 'USD',
                formattedPrice: '$54.00',
                sku: 'WIX-8008',
                brand: 'KilnHouse',
              },
            },
          },
        },
      },
    },
    guardrailNotes: 'Wix Stores wix-warmup-data / __INITIAL_STATE__ hydration + JSON-LD extraction.',
  }),
  makeCommerceFixture({
    num: 9,
    slug: 'square-online',
    wave: '2B',
    authMode: 'html',
    host: 'shop9.square.site',
    entryUrl: 'https://shop9.square.site/product/sourdough-starter-crock/9',
    productTitle: 'Stoneware Sourdough Starter Crock',
    sku: 'SQ-9009',
    price: '38.00',
    brand: 'HearthBake',
    description: 'Breathable stoneware fermentation crock with vented oak lid.',
    htmlMode: 'hydration',
    hydrationVar: '__BOOTSTRAP_STATE__',
    hydrationData: {
      storeInfo: { currency: 'USD', merchant_id: 'SQ-9009', accepting_orders: true },
      storefront: {
        product: { id: 'SQ-9009', name: 'Stoneware Sourdough Starter Crock', price: 38.0, currency: 'USD' },
      },
    },
    guardrailNotes: 'Square Online __BOOTSTRAP_STATE__ hydration + JSON-LD extraction.',
  }),
  makeCommerceFixture({
    num: 10,
    slug: 'spree-solidus',
    wave: '2B',
    authMode: 'pub',
    host: 'spree-10.example.com',
    entryUrl: 'https://spree-10.example.com/products/canvas-bikepacking-frame-bag',
    twinUrl: 'https://spree-10.example.com/api/v2/storefront/products/canvas-bikepacking-frame-bag?include=variants,images',
    productTitle: 'Waxed Canvas Bikepacking Frame Bag',
    sku: 'SPREE-1010',
    price: '129.00',
    brand: 'PrairiePack',
    description: 'Water-resistant 18oz waxed canvas half-frame bag with YKK AquaGuard zipper.',
    headExtras: '<meta name="spree_api" content="/api/v2/storefront">',
    twinBody: {
      data: {
        id: '1010',
        type: 'product',
        attributes: {
          name: 'Waxed Canvas Bikepacking Frame Bag',
          description: 'Water-resistant 18oz waxed canvas half-frame bag with YKK AquaGuard zipper.',
          price: 129.0,
          currency: 'USD',
        },
        relationships: {
          variants: { data: [{ id: 'v-1010', type: 'variant' }] },
        },
      },
      included: [
        {
          id: 'v-1010',
          type: 'variant',
          attributes: {
            sku: 'SPREE-1010',
            price: 129.0,
            currency: 'USD',
            in_stock: true,
          },
        },
      ],
    },
    twinTokens: ['SPREE-1010'],
    guardrailNotes: 'Universal Spree / Solidus /api/v2/storefront/products JSON:API twin.',
  }),
  makeCommerceFixture({
    num: 11,
    slug: 'medusa',
    wave: '2B',
    authMode: 'page-key',
    host: 'medusa-11.example.com',
    entryUrl: 'https://medusa-11.example.com/products/titanium-camp-mug',
    twinUrl: 'https://medusa-11.example.com/store/products',
    productTitle: 'Double-Wall Titanium Camp Mug',
    sku: 'MED-1111',
    price: '42.00',
    brand: 'RidgeLine',
    description: 'Ultralight 450ml Grade-1 titanium mug with folding handles.',
    htmlMode: 'page-key',
    pageKeyConfig: {
      apiKey: 'pk_medusa_publishable_demo_11',
      endpoint: 'https://medusa-11.example.com/store/products',
    },
    twinBody: {
      products: [
        {
          id: 'prod_1111',
          title: 'Double-Wall Titanium Camp Mug',
          handle: 'titanium-camp-mug',
          description: 'Ultralight 450ml Grade-1 titanium mug with folding handles.',
          variants: [{ id: 'var_1111', sku: 'MED-1111', prices: [{ amount: 4200, currency_code: 'usd' }] }],
        },
      ],
    },
    twinTokens: ['MED-1111', 'USD 42.00'],
    guardrailNotes: 'MedusaJS v1/v2 /store/products gated by allowPageKeyTwins; falls back to HTML/JSON-LD.',
  }),
  makeCommerceFixture({
    num: 12,
    slug: 'saleor',
    wave: '2B',
    authMode: 'pub',
    host: 'saleor-12.example.com',
    entryUrl: 'https://saleor-12.example.com/products/merino-base-layer',
    twinUrl: 'https://saleor-12.example.com/graphql/',
    productTitle: 'Alpine Merino 200 Base Layer',
    sku: 'SAL-1212',
    price: '98.00',
    brand: 'SummitWeave',
    description: 'Flatlock-stitched 100% merino wool crew top.',
    headExtras: '<meta name="saleor-storefront" content="/graphql/">',
    twinBody: {
      data: {
        products: {
          edges: [
            {
              node: {
                id: 'UHJvZHVjdDoxMjEy',
                name: 'Alpine Merino 200 Base Layer',
                slug: 'merino-base-layer',
                pricing: { priceRange: { start: { gross: { amount: 98.0, currency: 'USD' } } } },
              },
            },
          ],
        },
      },
    },
    twinTokens: ['merino-base-layer'],
    guardrailNotes: 'Universal Saleor storefront bounded GraphQL twin.',
  }),
  makeCommerceFixture({
    num: 13,
    slug: 'prestashop',
    wave: '2B',
    authMode: 'html',
    host: 'presta-13.example.com',
    entryUrl: 'https://presta-13.example.com/en/tools/13-carbon-spoke-key.html',
    productTitle: 'CNC Machined Spoke Key Set',
    sku: 'PS-1313',
    price: '29.50',
    brand: 'WheelTrue',
    description: 'Four-sided hardened steel nipple wrenches for 3.23mm to 3.45mm spokes.',
    htmlMode: 'jsonld',
    metaTags: { generator: 'PrestaShop 8.1' },
    headExtras: '<script>var prestashop = {};</script>',
    guardrailNotes: 'Universal PrestaShop JSON-LD + quickview HTML extraction.',
  }),
  makeCommerceFixture({
    num: 14,
    slug: 'legacy-cart',
    wave: '2B',
    authMode: 'html',
    host: 'legacy-cart-14.example.com',
    entryUrl: 'https://legacy-cart-14.example.com/index.php?route=product/product&product_id=1414',
    productTitle: 'Brass Pressure Gauge 160 PSI',
    sku: 'LEG-1414',
    price: '24.95',
    brand: 'ValveTech',
    description: 'Liquid-filled 1/4-inch NPT brass pressure gauge.',
    htmlMode: 'jsonld',
    guardrailNotes: 'Multi-platform legacy cart (OpenCart/nopCommerce/Shift4Shop/Volusion) JSON-LD/microdata.',
  }),
  makeCommerceFixture({
    num: 15,
    slug: 'headless-commerce',
    wave: '2B',
    authMode: 'html',
    host: 'headless-15.example.com',
    entryUrl: 'https://headless-15.example.com/p/modular-standing-desk-frame',
    productTitle: 'Dual-Motor Standing Desk Frame',
    sku: 'HDC-1515',
    price: '499.00',
    brand: 'ErgoBench',
    description: 'Three-stage electric height-adjustable steel desk frame.',
    htmlMode: 'hydration',
    hydrationVar: '__NEXT_DATA__',
    scriptId: '__NEXT_DATA__',
    headExtras: '<meta name="commerce-platform" content="commercetools">',
    bodyExtras: '<div class="ep-product" data-commercetools-sku="HDC-1515"></div>',
    hydrationData: {
      props: {
        pageProps: {
          product: { sku: 'HDC-1515', name: 'Dual-Motor Standing Desk Frame', price: 499.0, brand: 'ErgoBench' },
        },
      },
    },
    guardrailNotes: 'Headless commerce (commercetools/Elastic Path/Kibo/Optimizely) __NEXT_DATA__ hydration.',
  }),

  // ========================
  // B. On-Site Search (U) #16-#22
  // ========================
  makeSearchFixture({
    num: 16,
    slug: 'algolia',
    wave: '2A',
    authMode: 'page-key',
    host: 'algolia-16.example.com',
    entryUrl: 'https://algolia-16.example.com/search?q=gravel+tires',
    twinUrl: 'https://algolia-16.example.com/1/indexes/products/query',
    query: 'gravel tires',
    provider: 'algolia',
    appId: 'ALGDEMO16',
    apiKey: 'search_only_key_algolia_16',
    resultTitle: 'Pathfinder Pro 700x42 Tubeless Tire',
    resultSku: 'ALG-1601',
    twinMarker: 'ALGOLIA_PAGE_KEY_TWIN_16',
    twinBody: {
      query: 'gravel tires',
      nbHits: 1,
      hits: [
        {
          objectID: 'ALG-1601',
          title: 'Pathfinder Pro 700x42 Tubeless Tire',
          sku: 'ALG-1601',
          brand: 'ALGOLIA_PAGE_KEY_TWIN_16',
          price: 189.0,
          inStock: true,
        },
      ],
    },
    guardrailNotes: 'Wave 2A multiplier; page-key gated by allowPageKeyTwins, falls back to HTML/JSON-LD.',
  }),
  makeSearchFixture({
    num: 17,
    slug: 'searchspring',
    wave: '2A',
    authMode: 'pub',
    host: 'api.searchspring.net',
    entryUrl: 'https://api.searchspring.net/search?q=hydration+pack',
    twinUrl: 'https://api.searchspring.net/api/search/search.json?siteId=ss17demo&q=hydration+pack&resultsFormat=native',
    query: 'hydration pack',
    provider: 'searchspring',
    appId: 'ss17demo',
    apiKey: '',
    resultTitle: 'Raptor 14L Trail Hydration Pack',
    resultSku: 'SS-1701',
    twinMarker: 'SEARCHSPRING_PUB_TWIN_17',
    bodyExtras: '<div data-searchspring-site="ss17demo"></div>',
    twinBody: {
      query: 'hydration pack',
      pagination: { totalResults: 1 },
      results: [
        {
          uid: 'SS-1701',
          sku: 'SS-1701',
          name: 'Raptor 14L Trail Hydration Pack',
          brand: 'SEARCHSPRING_PUB_TWIN_17',
          price: 189.0,
        },
      ],
    },
    guardrailNotes: 'Wave 2A public Searchspring JSON search API multiplier.',
  }),
  makeSearchFixture({
    num: 18,
    slug: 'constructor-io',
    wave: '2B',
    authMode: 'page-key',
    host: 'constructor-18.example.com',
    entryUrl: 'https://constructor-18.example.com/search?q=bike+helmet',
    twinUrl: 'https://constructor-18.example.com/search/bike%20helmet?key=key_cnstrc_demo_18',
    query: 'bike helmet',
    provider: 'constructor-io',
    appId: 'cnstrc-18',
    apiKey: 'key_cnstrc_demo_18',
    resultTitle: 'Vortex MIPS Trail Helmet',
    resultSku: 'CIO-1801',
    twinMarker: 'CONSTRUCTOR_PAGE_KEY_TWIN_18',
    twinBody: {
      request: { term: 'bike helmet' },
      response: {
        total_num_results: 1,
        results: [
          {
            value: 'Vortex MIPS Trail Helmet',
            data: {
              id: 'CIO-1801',
              sku: 'CIO-1801',
              brand: 'CONSTRUCTOR_PAGE_KEY_TWIN_18',
              price: 189.0,
              currency: 'USD',
            },
          },
        ],
      },
    },
    guardrailNotes: 'Gated by allowPageKeyTwins; falls back to HTML/JSON-LD when OFF.',
  }),
  makeSearchFixture({
    num: 19,
    slug: 'bloomreach-discovery',
    wave: '2B',
    authMode: 'page-key',
    host: 'bloomreach-19.example.com',
    entryUrl: 'https://bloomreach-19.example.com/search?q=led+headlight',
    twinUrl: 'https://bloomreach-19.example.com/api/v1/core/?account_id=1919&auth_key=br_demo_19&q=led+headlight',
    query: 'led headlight',
    provider: 'bloomreach-discovery',
    appId: '1919',
    apiKey: 'br_demo_19',
    resultTitle: 'Lumen 1200 USB-C Commuter Headlight',
    resultSku: 'BR-1901',
    twinMarker: 'BLOOMREACH_PAGE_KEY_TWIN_19',
    twinBody: {
      response: {
        numFound: 1,
        docs: [
          {
            pid: 'BR-1901',
            title: 'Lumen 1200 USB-C Commuter Headlight',
            brand: 'BLOOMREACH_PAGE_KEY_TWIN_19',
            price: 189.0,
            currency: 'USD',
          },
        ],
      },
    },
    guardrailNotes: 'Gated by allowPageKeyTwins; falls back to HTML/JSON-LD when OFF.',
  }),
  makeSearchFixture({
    num: 20,
    slug: 'klevu',
    wave: '2B',
    authMode: 'page-key',
    host: 'klevu-20.example.com',
    entryUrl: 'https://klevu-20.example.com/search?q=torque+bit',
    twinUrl: 'https://klevu-20.example.com/cs/v2/search?apiKey=klevu-demo-20',
    query: 'torque bit',
    provider: 'klevu',
    appId: 'klevu-20',
    apiKey: 'klevu-demo-20',
    resultTitle: 'Hex Torx Precision Bit Set 12pc',
    resultSku: 'KLV-2001',
    twinMarker: 'KLEVU_PAGE_KEY_TWIN_20',
    twinBody: {
      meta: { responseCode: 200 },
      queryResults: [
        {
          id: 'productList',
          meta: { searchedTerm: 'torque bit', totalResultsFound: 1 },
          records: [
            {
              id: 'KLV-2001',
              sku: 'KLV-2001',
              name: 'Hex Torx Precision Bit Set 12pc',
              brand: 'KLEVU_PAGE_KEY_TWIN_20',
              salePrice: 189.0,
              currency: 'USD',
            },
          ],
        },
      ],
    },
    guardrailNotes: 'Gated by allowPageKeyTwins; falls back to HTML/JSON-LD when OFF.',
  }),
  makeSearchFixture({
    num: 21,
    slug: 'coveo',
    wave: '2B',
    authMode: 'page-key',
    host: 'coveo-21.example.com',
    entryUrl: 'https://coveo-21.example.com/search?q=firmware+release',
    twinUrl: 'https://coveo-21.example.com/rest/search/v2?organizationId=coveo21demo',
    query: 'firmware release',
    provider: 'coveo',
    appId: 'coveo21demo',
    apiKey: 'xx-coveo-public-token-21',
    resultTitle: 'Controller Firmware v4.8 Release Notes',
    resultSku: 'COV-2101',
    twinMarker: 'COVEO_PAGE_KEY_TWIN_21',
    twinBody: {
      totalCount: 1,
      results: [
        {
          uniqueId: 'COV-2101',
          title: 'Controller Firmware v4.8 Release Notes',
          excerpt: 'COVEO_PAGE_KEY_TWIN_21',
          raw: {
            source: 'COVEO_PAGE_KEY_TWIN_21',
            ec_brand: 'COVEO_PAGE_KEY_TWIN_21',
            ec_price: 189.0,
            ec_currency: 'USD',
          },
        },
      ],
    },
    guardrailNotes: 'Gated by allowPageKeyTwins; falls back to HTML/JSON-LD when OFF.',
  }),
  makeSearchFixture({
    num: 22,
    slug: 'small-search',
    wave: '2B',
    authMode: 'page-key',
    host: 'small-search-22.example.com',
    entryUrl: 'https://small-search-22.example.com/search?q=chain+lube',
    twinUrl: 'https://small-search-22.example.com/getresults?api_key=searchanise_demo_22&q=chain+lube',
    query: 'chain lube',
    provider: 'small-search',
    appId: 'searchanise-22',
    apiKey: 'searchanise_demo_22',
    resultTitle: 'Dry Ceramic Drivetrain Chain Lube 4oz',
    resultSku: 'SMS-2201',
    twinMarker: 'SMALL_SEARCH_PAGE_KEY_TWIN_22',
    twinBody: {
      totalItems: 1,
      items: [
        {
          product_id: 'SMS-2201',
          product_code: 'SMS-2201',
          title: 'Dry Ceramic Drivetrain Chain Lube 4oz',
          brand: 'SMALL_SEARCH_PAGE_KEY_TWIN_22',
          price: 189.0,
          currency: 'USD',
        },
      ],
    },
    guardrailNotes: 'Searchanise/Doofinder/Findify/Nosto pack; gated by allowPageKeyTwins.',
  }),

  // ========================
  // C. Product Reviews (U) #23-#29
  // ========================
  makeReviewsFixture({
    num: 23,
    slug: 'bazaarvoice',
    wave: '2A',
    authMode: 'page-key',
    host: 'bazaarvoice-23.example.com',
    entryUrl: 'https://bazaarvoice-23.example.com/p/insulated-cooler-45qt',
    twinUrl: 'https://bazaarvoice-23.example.com/data/reviews.json?apiversion=5.4&passkey=bv_passkey_23&Filter=ProductId:BV-2301',
    productName: 'Rotomolded Expedition Cooler 45QT',
    reviewAuthor: 'Maya Thompson',
    reviewBody: 'Held ice for five full days in desert camp temperatures.',
    twinMarker: 'BAZAARVOICE_PAGE_KEY_TWIN_23',
    pageKeyConfig: { apiKey: 'bv_passkey_23', appId: 'BV-2301' },
    twinBody: {
      TotalResults: 1,
      productName: 'Rotomolded Expedition Cooler 45QT',
      averageRating: 5,
      Results: [
        {
          Id: 'rev-23',
          Title: 'BAZAARVOICE_PAGE_KEY_TWIN_23',
          ReviewText: 'Held ice for five full days in desert camp temperatures.',
          Rating: 5,
          UserNickname: 'Maya Thompson',
        },
      ],
    },
    guardrailNotes: 'Wave 2A multiplier; Bazaarvoice passkey gated by allowPageKeyTwins.',
  }),
  makeReviewsFixture({
    num: 24,
    slug: 'powerreviews',
    wave: '2A',
    authMode: 'page-key',
    host: 'powerreviews-24.example.com',
    entryUrl: 'https://powerreviews-24.example.com/p/ultralight-trekking-poles',
    twinUrl: 'https://powerreviews-24.example.com/m/2424/l/en_US/product/PR-2401/reviews?apikey=pr_key_24',
    productName: 'Carbon Lock Trekking Poles Pair',
    reviewAuthor: 'Devon Park',
    reviewBody: 'Zero rattle on rocky descents and quick flick-lock adjustment.',
    twinMarker: 'POWERREVIEWS_PAGE_KEY_TWIN_24',
    pageKeyConfig: { apiKey: 'pr_key_24', appId: '2424' },
    twinBody: {
      productName: 'Carbon Lock Trekking Poles Pair',
      averageRating: 5,
      results: [
        {
          rollup: { average_rating: 5, review_count: 1 },
          reviews: [
            {
              ugc_id: 'rev-24',
              details: {
                headline: 'POWERREVIEWS_PAGE_KEY_TWIN_24',
                comments: 'Zero rattle on rocky descents and quick flick-lock adjustment.',
                nickname: 'Devon Park',
              },
              metrics: { rating: 5 },
            },
          ],
        },
      ],
    },
    guardrailNotes: 'Wave 2A multiplier; PowerReviews Read API key gated by allowPageKeyTwins.',
  }),
  makeReviewsFixture({
    num: 25,
    slug: 'yotpo',
    wave: '2A',
    authMode: 'pub',
    host: 'api-cdn.yotpo.com',
    entryUrl: 'https://api-cdn.yotpo.com/products/wireless-bike-computer',
    twinUrl: 'https://api-cdn.yotpo.com/v1/widget/yotpoApp25demo/products/YOT-2501/reviews.json',
    productName: 'GPS Route Pro Bike Computer',
    reviewAuthor: 'Elena Cruz',
    reviewBody: '30-hour battery life and crisp turn-by-turn breadcrumb maps.',
    twinMarker: 'YOTPO_PUB_TWIN_25',
    headExtras: '<script src="https://staticw2.yotpo.com/yotpoApp25demo/widget.js"></script>',
    bodyExtras: '<div class="yotpo yotpo-main-widget" data-product-id="YOT-2501" data-yotpo-product-id="YOT-2501"></div>',
    twinBody: {
      response: {
        bottomline: { total_review: 1, average_score: 5 },
        products: [{ id: 'YOT-2501', name: 'GPS Route Pro Bike Computer' }],
        reviews: [
          {
            id: 2501,
            title: 'YOTPO_PUB_TWIN_25',
            content: '30-hour battery life and crisp turn-by-turn breadcrumb maps.',
            score: 5,
            user: { display_name: 'Elena Cruz' },
          },
        ],
      },
    },
    guardrailNotes: 'Wave 2A public Yotpo widget JSON multiplier.',
  }),
  makeReviewsFixture({
    num: 26,
    slug: 'okendo',
    wave: '2B',
    authMode: 'pub',
    host: 'api.okendo.io',
    entryUrl: 'https://api.okendo.io/v1/stores/okendo26/products/OK-2601/reviews',
    twinUrl: null,
    productName: 'Merino Cushion Running Socks',
    reviewAuthor: 'Jordan Miller',
    reviewBody: 'Blister-free across two marathons with great arch support.',
    twinMarker: 'OKENDO_PUB_TWIN_26',
    entryBody: {
      productName: 'Merino Cushion Running Socks',
      averageRating: 5,
      total: 1,
      reviews: [
        {
          reviewId: 'rev-26',
          title: 'OKENDO_PUB_TWIN_26',
          body: 'Blister-free across two marathons with great arch support.',
          rating: 5,
          reviewer: { displayName: 'Jordan Miller' },
        },
      ],
    },
    guardrailNotes: 'Keyless public Okendo reviews JSON widget.',
  }),
  makeReviewsFixture({
    num: 27,
    slug: 'judge-me',
    wave: '2B',
    authMode: 'pub',
    host: 'judge.me',
    entryUrl: 'https://judge.me/api/v1/widgets/product_review?shop_domain=judgeme-27.example.com&external_id=2701',
    twinUrl: null,
    productName: 'Pre-Seasoned Cast Iron Skillet 12in',
    reviewAuthor: 'Samuel Ortiz',
    reviewBody: 'Even heat retention and smooth cooking surface right out of the box.',
    twinMarker: 'JUDGEME_PUB_TWIN_27',
    entryBody: {
      product: {
        title: 'Pre-Seasoned Cast Iron Skillet 12in',
        average_rating: 5,
        review_count: 1,
      },
      reviews: [
        {
          id: 'rev-27',
          title: 'JUDGEME_PUB_TWIN_27',
          body: 'Even heat retention and smooth cooking surface right out of the box.',
          rating: 5,
          reviewer: { name: 'Samuel Ortiz' },
        },
      ],
    },
    guardrailNotes: 'Keyless public Judge.me widget JSON endpoint.',
  }),
  makeReviewsFixture({
    num: 28,
    slug: 'stamped-loox-junip',
    wave: '2B',
    authMode: 'pub',
    host: 'stamped.io',
    entryUrl: 'https://stamped.io/api/widget/reviews?storeUrl=stamped-28.example.com&productId=2801',
    twinUrl: null,
    productName: 'Full-Grain Leather Saddle Tool Roll',
    reviewAuthor: 'Claire Bennett',
    reviewBody: 'Fits spare tube, CO2 inflator, and multi-tool without rattling.',
    twinMarker: 'STAMPED_LOOX_JUNIP_TWIN_28',
    entryBody: {
      rating: 5,
      total: 1,
      data: [
        {
          id: 'rev-28',
          productName: 'Full-Grain Leather Saddle Tool Roll',
          reviewTitle: 'STAMPED_LOOX_JUNIP_TWIN_28',
          reviewMessage: 'Fits spare tube, CO2 inflator, and multi-tool without rattling.',
          reviewRating: 5,
          author: 'Claire Bennett',
        },
      ],
    },
    guardrailNotes: 'Keyless public Stamped/Loox/Junip review widget JSON pack.',
  }),
  makeReviewsFixture({
    num: 29,
    slug: 'trustpilot',
    wave: '2B',
    authMode: 'html',
    host: 'www.trustpilot.com',
    entryUrl: 'https://www.trustpilot.com/review/edgefetch-demo.example.com',
    productName: 'EdgeFetch Demo Merchant',
    reviewAuthor: 'Hannah Reed',
    reviewBody: 'Fast order fulfillment and accurate spec documentation.',
    hydrationData: {
      props: {
        pageProps: {
          businessUnit: { displayName: 'EdgeFetch Demo Merchant', trustScore: 4.8, numberOfReviews: 1 },
          reviews: [
            {
              id: 'tp-2901',
              title: 'Reliable equipment supplier',
              text: 'Fast order fulfillment and accurate spec documentation.',
              rating: 5,
              consumer: { displayName: 'Hannah Reed' },
            },
          ],
        },
      },
    },
    guardrailNotes: 'Trustpilot __NEXT_DATA__ JSON-in-HTML hydration extractor.',
  }),

  // ========================
  // D. Dealer Locators (U) #30-#35
  // ========================
  makeLocatorFixture({
    num: 30,
    slug: 'stockist',
    wave: '2A',
    authMode: 'pub',
    host: 'stockist.co',
    entryUrl: 'https://stockist.co/pages/store-locator',
    twinUrl: 'https://stockist.co/api/v1/u3030/locations/all',
    storeName: 'Boulder Front Range Cyclery',
    city: 'Boulder',
    state: 'CO',
    postalCode: '80302',
    twinMarker: 'STOCKIST_PUB_TWIN_30',
    bodyExtras: '<div id="stockist-widget" data-stockist-widget-tag="u3030"></div>',
    guardrailNotes: 'Wave 2A multiplier; public Stockist JSON store map.',
  }),
  makeLocatorFixture({
    num: 31,
    slug: 'storemapper',
    wave: '2A',
    authMode: 'pub',
    host: 'www.storemapper.co',
    entryUrl: 'https://www.storemapper.co/pages/dealers',
    twinUrl: 'https://www.storemapper.co/api/users/3131/stores.json',
    storeName: 'Cascadia Bike & Trail Co',
    city: 'Bellingham',
    state: 'WA',
    postalCode: '98225',
    twinMarker: 'STOREMAPPER_PUB_TWIN_31',
    bodyExtras: '<div id="storemapper" data-storemapper="3131"></div><script>var storemapper_user_id = "3131";</script>',
    guardrailNotes: 'Wave 2A multiplier; public Storemapper JSON store map.',
  }),
  makeLocatorFixture({
    num: 32,
    slug: 'storerocket',
    wave: '2A',
    authMode: 'pub',
    host: 'storerocket.io',
    entryUrl: 'https://storerocket.io/locations',
    twinUrl: 'https://storerocket.io/api/user/sr3232/locations',
    storeName: 'Moab Red Rock Outfitter',
    city: 'Moab',
    state: 'UT',
    postalCode: '84532',
    twinMarker: 'STOREROCKET_PUB_TWIN_32',
    bodyExtras: '<div id="storerocket-widget" data-storerocket-id="sr3232"></div>',
    guardrailNotes: 'Wave 2A multiplier; public StoreRocket JSON store map.',
  }),
  makeLocatorFixture({
    num: 33,
    slug: 'yext-locator',
    wave: '2A',
    authMode: 'page-key',
    host: 'yext-33.example.com',
    entryUrl: 'https://yext-33.example.com/locations/co/denver',
    twinUrl: 'https://yext-33.example.com/v2/accounts/me/entities?api_key=yext_demo_33&v=20261101',
    storeName: 'Mile High Service Center',
    city: 'Denver',
    state: 'CO',
    postalCode: '80202',
    twinMarker: 'YEXT_PAGE_KEY_TWIN_33',
    pageKeyConfig: { apiKey: 'yext_demo_33', appId: 'yext-33' },
    twinBody: {
      response: {
        entities: [
          {
            meta: { id: 'loc-33' },
            name: 'Mile High Service Center',
            address: {
              line1: '100 Main St (YEXT_PAGE_KEY_TWIN_33)',
              city: 'Denver',
              region: 'CO',
              postalCode: '80202',
              countryCode: 'US',
            },
          },
        ],
      },
    },
    guardrailNotes: 'Wave 2A multiplier; embedded Yext key gated by allowPageKeyTwins.',
  }),
  makeLocatorFixture({
    num: 34,
    slug: 'dealer-locator-pack',
    wave: '2B',
    authMode: 'page-key',
    host: 'locator-pack-34.example.com',
    entryUrl: 'https://locator-pack-34.example.com/find-a-dealer',
    twinUrl: 'https://locator-pack-34.example.com/v1/sp3434/locations?rq=80302',
    storeName: 'Wasatch Trail Bike Works',
    city: 'Salt Lake City',
    state: 'UT',
    postalCode: '84101',
    twinMarker: 'DEALER_LOCATOR_PAGE_KEY_TWIN_34',
    pageKeyConfig: { apiKey: 'sp_public_3434', appId: 'sp3434' },
    guardrailNotes: 'MetaLocator/Bullseye/Storepoint/Where2GetIt pack; gated by allowPageKeyTwins.',
  }),
  makeLocatorFixture({
    num: 35,
    slug: 'google-my-maps-kml',
    wave: '2B',
    authMode: 'pub',
    host: 'www.google.com',
    entryUrl: 'https://www.google.com/maps/d/viewer?mid=1DemoMap3535',
    twinUrl: 'https://www.google.com/maps/d/kml?mid=1DemoMap3535&forcekml=1',
    storeName: 'Front Range Trailhead Network',
    city: 'Golden',
    state: 'CO',
    postalCode: '80401',
    twinMarker: 'GOOGLE_MY_MAPS_KML_35',
    isKml: true,
    guardrailNotes: 'Public Google My Maps KML/XML export endpoint.',
  }),

  // ========================
  // E. Bicycle Industry (US) #36-#42
  // ========================
  {
    id: 'smartetailing',
    num: 36,
    slug: 'smartetailing',
    wave: '2A',
    category: 'E. Bicycle Industry (US)',
    authMode: 'html',
    host: 'smartetailing-36.example.com',
    entryUrl: 'https://smartetailing-36.example.com/product/trek-domane-sl-6-gen-4-419112-1.htm',
    twinUrl: null,
    htmlBody: buildHtmlWithJsonLd({
      title: 'Trek Domane SL 6 Gen 4',
      description: '500 Series OCLV Carbon endurance road bike with Shimano 105 Di2.',
      url: 'https://smartetailing-36.example.com/product/trek-domane-sl-6-gen-4-419112-1.htm',
      jsonLd: {
        '@context': 'https://schema.org',
        '@type': 'Product',
        name: 'Trek Domane SL 6 Gen 4',
        sku: 'SE-419112',
        brand: { '@type': 'Brand', name: 'Trek' },
        offers: { '@type': 'Offer', price: '4699.99', priceCurrency: 'USD' },
      },
      bodyHtml: `<section class="seProductDetail">
        <div class="seDealerInfo">Boulder Cycle Sport — Authorized IBD</div>
        <table class="seSpecTable"><tr><th>Drivetrain</th><td>Shimano 105 Di2 12-speed</td></tr><tr><th>Frame</th><td>500 Series OCLV Carbon</td></tr></table>
      </section>`,
    }),
    twinBody: null,
    twinContentType: null,
    robotsTxt: buildRobotsTxt(),
    expectedTokens: ['Trek Domane SL 6 Gen 4', 'SE-419112', 'Shimano 105 Di2'],
    expectedFields: { title: 'Trek Domane SL 6 Gen 4', sku: 'SE-419112', price: '4699.99', dealer: 'Boulder Cycle Sport' },
    isPageKey: false,
    guardrailNotes: 'Wave 2A SmartEtailing IBD bike shop platform multiplier.',
  },
  makeApiOrGovFixture({
    num: 37,
    slug: 'bike-index',
    wave: '2B',
    category: 'E. Bicycle Industry (US)',
    authMode: 'pub',
    host: 'bikeindex.org',
    entryUrl: 'https://bikeindex.org/bikes/1754321',
    twinUrl: 'https://bikeindex.org/api/v3/bikes/1754321',
    title: '2024 Santa Cruz Hightower C S',
    summary: 'Registered mountain bike frame serial SC-HT-2024-9981.',
    recordId: '1754321',
    twinPayload: {
      bike: {
        id: 1754321,
        title: '2024 Santa Cruz Hightower C S',
        serial: 'SC-HT-2024-9981',
        manufacturer_name: 'Santa Cruz',
        frame_model: 'Hightower C S',
        year: 2024,
        stolen: false,
      },
    },
    guardrailNotes: 'Keyless public Bike Index API v3 JSON twin.',
  }),
  {
    id: 'specialized',
    num: 38,
    slug: 'specialized',
    wave: '2B',
    category: 'E. Bicycle Industry (US)',
    authMode: 'html',
    host: 'www.specialized.com',
    entryUrl: 'https://www.specialized.com/us/en/tarmac-sl8-pro/p/216955',
    twinUrl: null,
    htmlBody: buildHtmlWithJsonLd({
      title: 'Tarmac SL8 Pro — Ultegra Di2',
      description: 'FACT 10r Carbon race bike with Roval Rapide CL II wheels.',
      url: 'https://www.specialized.com/us/en/tarmac-sl8-pro/p/216955',
      jsonLd: {
        '@context': 'https://schema.org',
        '@type': 'Product',
        name: 'Tarmac SL8 Pro — Ultegra Di2',
        sku: '94924-1054',
        brand: { '@type': 'Brand', name: 'Specialized' },
        offers: { '@type': 'Offer', price: '8500.00', priceCurrency: 'USD' },
      },
      bodyHtml: `<section class="geometry-table">
        <table><tr><th>Size</th><th>Stack</th><th>Reach</th></tr><tr><td>54</td><td>534mm</td><td>387mm</td></tr></table>
      </section>`,
    }),
    twinBody: null,
    twinContentType: null,
    robotsTxt: buildRobotsTxt({ crawlDelay: 2 }),
    expectedTokens: ['Tarmac SL8 Pro', '94924-1054', '534mm', '387mm'],
    expectedFields: { title: 'Tarmac SL8 Pro — Ultegra Di2', sku: '94924-1054', stack: '534mm', reach: '387mm' },
    isPageKey: false,
    guardrailNotes: 'Respects robots.txt and rate limits; structured geometry & spec HTML/JSON-LD.',
  },
  {
    id: 'outdoor-retail-specs',
    num: 39,
    slug: 'outdoor-retail-specs',
    wave: '2B',
    category: 'E. Bicycle Industry (US)',
    authMode: 'html',
    host: 'www.rei.com',
    entryUrl: 'https://www.rei.com/product/230456/co-op-cycles-adv-2-2-bike',
    twinUrl: null,
    htmlBody: buildHtmlWithJsonLd({
      title: 'Co-op Cycles ADV 2.2 Gravel Bike',
      description: '6061 aluminum adventure gravel bike with Shimano GRX drivetrain.',
      url: 'https://www.rei.com/product/230456/co-op-cycles-adv-2-2-bike',
      jsonLd: {
        '@context': 'https://schema.org',
        '@type': 'Product',
        name: 'Co-op Cycles ADV 2.2 Gravel Bike',
        sku: '230456',
        brand: { '@type': 'Brand', name: 'Co-op Cycles' },
        offers: { '@type': 'Offer', price: '1399.00', priceCurrency: 'USD' },
      },
      bodyHtml: `<table class="tech-specs"><tr><th>Weight</th><td>23 lbs 6 oz</td></tr><tr><th>Tire Clearance</th><td>700x50mm</td></tr></table>`,
    }),
    twinBody: null,
    twinContentType: null,
    robotsTxt: buildRobotsTxt({ disallow: ['/account/', '/checkout/', '/api/internal/'], crawlDelay: 5 }),
    expectedTokens: ['Co-op Cycles ADV 2.2 Gravel Bike', '230456', '700x50mm'],
    expectedFields: { title: 'Co-op Cycles ADV 2.2 Gravel Bike', sku: '230456', weight: '23 lbs 6 oz' },
    isPageKey: false,
    minIntervalMs: 5000,
    disallowedPaths: ['/account/', '/checkout/', '/api/internal/'],
    guardrailNotes: 'Hard rate-limit + strict robots.txt enforcement for REI/Backcountry/Competitive Cyclist.',
  },
  makeApiOrGovFixture({
    num: 40,
    slug: 'trailforks-mtb-project',
    wave: '2B',
    category: 'E. Bicycle Industry (US)',
    authMode: 'key',
    host: 'www.trailforks.com',
    entryUrl: 'https://www.trailforks.com/trails/betasso-preserve-canyon-loop/',
    twinUrl: 'https://www.trailforks.com/api/1/trail?id=betasso-preserve-canyon-loop',
    title: 'Betasso Preserve Canyon Loop',
    summary: '3.2-mile intermediate singletrack loop west of Boulder, CO.',
    recordId: 'TF-40401',
    twinPayload: {
      return: {
        trailid: '40401',
        title: 'Betasso Preserve Canyon Loop',
        difficulty: 'Blue Square',
        distance_km: 5.15,
        status: 'Open / Dry',
      },
    },
    guardrailNotes: 'Official API key via shared key helper; pairs with Part 2 trailforks Virtual OAuth MCP.',
  }),
  makeKbOrCommunityFixture({
    num: 41,
    slug: 'ebike-state-laws',
    wave: '2B',
    category: 'E. Bicycle Industry (US)',
    authMode: 'html',
    host: 'www.peopleforbikes.org',
    entryUrl: 'https://www.peopleforbikes.org/electric-bikes/state-laws/colorado',
    articleTitle: 'Colorado Electric Bicycle State Law Summary (Class 1–3)',
    author: 'PeopleForBikes Policy Team',
    bodySummary: 'Colorado recognizes Class 1 (20 mph pedal-assist), Class 2 (20 mph throttle), and Class 3 (28 mph pedal-assist, min age 16).',
    guardrailNotes: 'Public HTML law/classification tables for e-bike state regulations.',
  }),
  makeKbOrCommunityFixture({
    num: 42,
    slug: 'cpsc-ebike-battery',
    wave: '2B',
    category: 'E. Bicycle Industry (US)',
    authMode: 'html',
    host: 'www.ul.com',
    entryUrl: 'https://www.ul.com/resources/ul-2849-ebike-4201',
    articleTitle: 'UL 2849 Electrical System Certification Record — VoltPack 48V',
    author: 'UL Product iQ / CPSC Compliance',
    bodySummary: 'Certified under ANSI/CAN/UL 2849 for e-bike battery pack, charger, and motor controller.',
    guardrailNotes: 'Public UL 2849 certification lookup HTML.',
  }),

  // ========================
  // F. Help Centers & Communities (U) #43-#54
  // ========================
  makeKbOrCommunityFixture({
    num: 43,
    slug: 'freshdesk-portal',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'html',
    host: 'support43.freshdesk.com',
    entryUrl: 'https://support43.freshdesk.com/support/solutions/articles/430001-webhook-retries',
    articleTitle: 'Configuring Exponential Webhook Retries',
    author: 'Support Engineering',
    bodySummary: 'Webhooks retry up to 5 times with exponential backoff on 5xx responses.',
    guardrailNotes: 'Freshdesk portal article/category HTML extraction (complements Wave 1 zendesk-hc).',
  }),
  makeKbOrCommunityFixture({
    num: 44,
    slug: 'intercom-help',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'html',
    host: 'help44.intercom.help',
    entryUrl: 'https://help44.intercom.help/en/articles/440001-sso-setup',
    articleTitle: 'Setting Up SAML 2.0 Single Sign-On',
    author: 'Platform Docs',
    bodySummary: 'Upload your IdP metadata XML and verify the Assertion Consumer Service URL.',
    guardrailNotes: 'Intercom Help Center article/collection HTML extraction.',
  }),
  makeKbOrCommunityFixture({
    num: 45,
    slug: 'helpscout-docs',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'html',
    host: 'docs45.helpscoutdocs.com',
    entryUrl: 'https://docs45.helpscoutdocs.com/article/4501-api-rate-limits',
    articleTitle: 'Understanding REST API Rate Limits',
    author: 'Docs Team',
    bodySummary: 'Standard plans allow 400 requests per minute with X-RateLimit-Remaining headers.',
    guardrailNotes: 'Help Scout Docs clean article HTML extraction.',
  }),
  makeKbOrCommunityFixture({
    num: 46,
    slug: 'kb-platform-pack',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'html',
    host: 'kb-pack-46.example.com',
    entryUrl: 'https://kb-pack-46.example.com/docs/v2/backup-verification',
    articleTitle: 'Automated Snapshot Backup Verification',
    author: 'Reliability Team',
    bodySummary: 'Document360/Helpjuice/KnowledgeOwl universal KB article extraction.',
    bodyHtmlOverride: `<article class="kb-article helpjuice-article-body-content">
      <p class="author">By Reliability Team</p>
      <div class="article-body"><p>Document360/Helpjuice/KnowledgeOwl universal KB article extraction.</p></div>
    </article>`,
    guardrailNotes: 'Universal KB pack (Document360, Helpjuice, KnowledgeOwl).',
  }),
  makeKbOrCommunityFixture({
    num: 47,
    slug: 'servicenow-kb',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'html',
    host: 'kb47.service-now.com',
    entryUrl: 'https://kb47.service-now.com/kb_view.do?sysparm_article=KB0047001',
    articleTitle: 'KB0047001 — VPN Split-Tunnel Troubleshooting',
    author: 'IT Service Desk',
    bodySummary: 'Verify DNS suffix routing before restarting the WireGuard tunnel service.',
    guardrailNotes: 'ServiceNow public KB article HTML extraction.',
  }),
  makeKbOrCommunityFixture({
    num: 48,
    slug: 'salesforce-knowledge',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'html',
    host: 'help48.force.com',
    entryUrl: 'https://help48.force.com/s/article/Warranty-Claim-Checklist',
    articleTitle: 'Hardware Warranty Claim Checklist',
    author: 'Customer Care',
    bodySummary: 'Include serial number photo, proof of purchase, and diagnostic log export.',
    guardrailNotes: 'Salesforce Experience Cloud public Knowledge article HTML.',
  }),
  makeKbOrCommunityFixture({
    num: 49,
    slug: 'confluence-public',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'pub',
    host: 'team49.atlassian.net',
    entryUrl: 'https://team49.atlassian.net/wiki/spaces/PUB/pages/49001/Architecture+Overview',
    twinUrl: 'https://team49.atlassian.net/wiki/rest/api/content/49001?expand=body.view,space,version,ancestors',
    articleTitle: 'Public System Architecture Overview',
    author: 'Staff Architecture',
    bodySummary: 'Keyless public Confluence REST content API extraction for anonymous public spaces.',
    twinBody: {
      id: '49001',
      type: 'page',
      status: 'current',
      title: 'Public System Architecture Overview',
      space: { key: 'PUB', name: 'Public Spaces' },
      version: {
        number: 3,
        when: '2026-10-15T12:00:00Z',
        by: { displayName: 'Staff Architecture' },
      },
      body: {
        view: {
          value: '<p>Keyless public Confluence REST content API extraction for anonymous public spaces.</p>',
        },
      },
    },
    guardrailNotes: 'Keyless public spaces only; private Atlassian spaces use Part 2 Atlassian MCP.',
  }),
  makeKbOrCommunityFixture({
    num: 50,
    slug: 'notion-public-site',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'pub',
    host: 'pub50.notion.site',
    entryUrl: 'https://pub50.notion.site/EdgeFetch-Public-Handbook-50001a2b3c4d5e6f7a8b9c0d1e2f3a4b',
    twinUrl: 'https://pub50.notion.site/api/v3/loadCachedPageChunk',
    articleTitle: 'EdgeFetch Public Engineering Handbook',
    author: 'Engineering Ops',
    bodySummary: 'Public Notion site page chunk extraction without authentication.',
    twinBody: {
      recordMap: {
        block: {
          '50001a2b-3c4d-5e6f-7a8b-9c0d1e2f3a4b': {
            value: {
              id: '50001a2b-3c4d-5e6f-7a8b-9c0d1e2f3a4b',
              type: 'page',
              properties: { title: [['EdgeFetch Public Engineering Handbook']] },
              content: ['50001a2b-3c4d-5e6f-7a8b-9c0d1e2f3a4c'],
            },
          },
          '50001a2b-3c4d-5e6f-7a8b-9c0d1e2f3a4c': {
            value: {
              id: '50001a2b-3c4d-5e6f-7a8b-9c0d1e2f3a4c',
              type: 'text',
              parent_id: '50001a2b-3c4d-5e6f-7a8b-9c0d1e2f3a4b',
              properties: {
                title: [['By Engineering Ops — Public Notion site page chunk extraction without authentication.']],
              },
            },
          },
        },
      },
    },
    guardrailNotes: 'Public pages only; authenticated Notion workspaces belong in Part 2 Notion MCP.',
  }),
  makeKbOrCommunityFixture({
    num: 51,
    slug: 'khoros-lithium',
    wave: '2A',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'pub',
    host: 'khoros-51.example.com',
    entryUrl: 'https://khoros-51.example.com/t5/Developer-Forum/OAuth-PKCE-Best-Practices/td-p/51001',
    twinUrl: 'https://khoros-51.example.com/api/2.0/messages/51001',
    articleTitle: 'OAuth 2.1 PKCE Best Practices Discussion',
    author: 'Community Moderator',
    bodySummary: 'Solved community thread covering S256 code_challenge verification.',
    bodyHtmlOverride: `<article class="kb-article lia-message">
      <p class="author">By Community Moderator</p>
      <div class="article-body"><p>Solved community thread covering S256 code_challenge verification.</p></div>
    </article>`,
    twinBody: {
      data: {
        id: '51001',
        subject: 'OAuth 2.1 PKCE Best Practices Discussion',
        author: { login: 'Community Moderator' },
        post_time: '2026-10-15T12:00:00Z',
        body: '<p>Solved community thread covering S256 code_challenge verification.</p>',
      },
    },
    guardrailNotes: 'Wave 2A Khoros / Lithium community API v2 JSON multiplier.',
  }),
  makeKbOrCommunityFixture({
    num: 52,
    slug: 'vanilla-forums',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'pub',
    host: 'vanilla-52.example.com',
    entryUrl: 'https://vanilla-52.example.com/discussion/52001/tubeless-rim-tape-width',
    twinUrl: 'https://vanilla-52.example.com/api/v2/discussions/52001',
    articleTitle: 'Choosing Tubeless Rim Tape Width for 25mm Internal Rims',
    author: 'WheelBuilder52',
    bodySummary: 'Use 27mm or 28mm tubeless tape so it seats into the center channel.',
    twinMarker: 'VANILLA_PUB_TWIN_52',
    twinBody: {
      discussionID: 52001,
      name: 'Choosing Tubeless Rim Tape Width for 25mm Internal Rims',
      body: '<p>Use 27mm or 28mm tubeless tape so it seats into the center channel. (VANILLA_PUB_TWIN_52)</p>',
      format: 'html',
      insertUser: { name: 'WheelBuilder52' },
      dateInserted: '2026-10-15T12:00:00Z',
    },
    guardrailNotes: 'Universal Vanilla Forums /api/v2/discussions keyless JSON twin.',
  }),
  makeKbOrCommunityFixture({
    num: 53,
    slug: 'classic-forum-pack',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'html',
    host: 'classic-forum-53.example.com',
    entryUrl: 'https://classic-forum-53.example.com/viewtopic.php?t=53001',
    articleTitle: 'Bottom Bracket Shell Facing Guide (BSA 68mm)',
    author: 'FrameShop53',
    bodySummary: 'Always apply cutting fluid when facing an aluminum BSA shell.',
    bodyHtmlOverride: `<h2 class="topic-title"><a>Bottom Bracket Shell Facing Guide (BSA 68mm)</a></h2>
    <div id="p53001" class="post">
      <dl class="postprofile"><dt><a class="username">FrameShop53</a></dt></dl>
      <div class="postbody"><div class="content"><p>Always apply cutting fluid when facing an aluminum BSA shell.</p></div></div>
    </div>`,
    guardrailNotes: 'Invision Community / vBulletin / phpBB post/author/timestamp/quote HTML rules.',
  }),
  makeKbOrCommunityFixture({
    num: 54,
    slug: 'modern-community-pack',
    wave: '2B',
    category: 'F. Help Centers & Communities (U)',
    authMode: 'html',
    host: 'modern-comm-54.example.com',
    entryUrl: 'https://modern-comm-54.example.com/c/announcements/q4-roadmap-thread',
    articleTitle: 'Q4 Community Product Feedback Thread',
    author: 'Product Lead',
    bodySummary: 'Higher Logic / Bettermode / Circle public community thread HTML extraction.',
    bodyHtmlOverride: `<article class="post-card">
      <span class="post-author__name">Product Lead</span>
      <div class="post__body"><p>Higher Logic / Bettermode / Circle public community thread HTML extraction.</p></div>
    </article>`,
    guardrailNotes: 'Public HTML extraction for Higher Logic, Bettermode, and Circle.',
  }),

  // ========================
  // G. Status & Changelogs (U) #55-#57
  // ========================
  makeApiOrGovFixture({
    num: 55,
    slug: 'atlassian-statuspage',
    wave: '2A',
    category: 'G. Status & Changelogs (U)',
    authMode: 'pub',
    host: 'svc55.statuspage.io',
    entryUrl: 'https://svc55.statuspage.io/api/v2/summary.json',
    twinUrl: null,
    title: 'CloudEdge Core API Status',
    summary: 'All Systems Operational — API Gateway and Webhook Delivery healthy.',
    recordId: 'SP-5501',
    entryBody: {
      page: { id: 'svc55', name: 'CloudEdge Core API Status', url: 'https://svc55.statuspage.io' },
      status: { indicator: 'none', description: 'All Systems Operational' },
      components: [{ id: 'comp-1', name: 'API Gateway', status: 'operational' }],
    },
    guardrailNotes: 'Wave 2A Atlassian Statuspage /api/v2/summary.json and incidents.json multiplier.',
  }),
  makeApiOrGovFixture({
    num: 56,
    slug: 'status-page-pack',
    wave: '2B',
    category: 'G. Status & Changelogs (U)',
    authMode: 'pub',
    host: 'status-pack-56.example.com',
    entryUrl: 'https://status-pack-56.example.com/',
    twinUrl: 'https://status-pack-56.example.com/summary.json',
    title: 'Telemetry Ingest Service Status',
    summary: 'Instatus / BetterStack / Status.io / Cachet public status JSON.',
    recordId: 'SPP-5601',
    metaTags: { generator: 'instatus' },
    twinPayload: {
      page: { name: 'Telemetry Ingest Service Status', status: 'UP' },
      // An answer without components is declined for a status page: the page itself lists them.
      components: [{ id: 'ingest-api', name: 'Ingest API', status: 'OPERATIONAL' }],
      activeIncidents: [],
    },
    guardrailNotes: 'Multi-platform status page pack (Instatus, BetterStack, Status.io, Cachet).',
  }),
  makeApiOrGovFixture({
    num: 57,
    slug: 'changelog-roadmap-pack',
    wave: '2B',
    category: 'G. Status & Changelogs (U)',
    authMode: 'pub',
    host: 'changelog-57.example.com',
    entryUrl: 'https://changelog-57.example.com/changelog.json',
    twinUrl: null,
    title: 'v2.9 Changelog — Streaming Tool Responses',
    summary: 'Added Streamable HTTP transport and incremental progress events.',
    recordId: 'CHG-5701',
    entryBody: {
      entries: [
        {
          id: 'CHG-5701',
          title: 'v2.9 Changelog — Streaming Tool Responses',
          publishedAt: '2026-11-01T00:00:00Z',
          category: 'Feature',
        },
      ],
    },
    guardrailNotes: 'Canny / Productboard Portal / Headway / Beamer / LaunchNotes public changelog twin.',
  }),

  // ========================
  // H. Headless CMS Twins (U) #58-#60
  // ========================
  makeApiOrGovFixture({
    num: 58,
    slug: 'aem',
    wave: '2A',
    category: 'H. Headless CMS Twins (U)',
    authMode: 'pub',
    host: 'aem-58.example.com',
    entryUrl: 'https://aem-58.example.com/content/brand/us/en/solutions.html',
    twinUrl: 'https://aem-58.example.com/content/brand/us/en/solutions.model.json',
    title: 'Enterprise Fleet Telemetry Solutions',
    summary: 'Adobe Experience Manager Sling Model Exporter JSON twin.',
    recordId: 'AEM-5801',
    twinPayload: {
      title: 'Enterprise Fleet Telemetry Solutions',
      ':type': 'brand/components/page',
      ':items': {
        root: { text: 'Real-time diagnostics and predictive maintenance.' },
      },
    },
    guardrailNotes: 'Wave 2A universal AEM .model.json / .infinity.json multiplier; falls back to HTML.',
  }),
  {
    id: 'headless-cms-delivery',
    num: 59,
    slug: 'headless-cms-delivery',
    wave: '2B',
    category: 'H. Headless CMS Twins (U)',
    authMode: 'page-key',
    host: 'headless-cms-59.example.com',
    entryUrl: 'https://headless-cms-59.example.com/guides/zero-trust-deployment?id=doc-59',
    twinUrl: 'https://headless-cms-59.example.com/spaces/space59/environments/master/entries/doc-59?access_token=cf_delivery_demo_59',
    htmlBody: buildPageKeyHtml({
      title: 'Zero-Trust Worker Deployment Guide',
      url: 'https://headless-cms-59.example.com/guides/zero-trust-deployment?id=doc-59',
      provider: 'contentful',
      appId: 'space59',
      apiKey: 'cf_delivery_demo_59',
      endpoint: 'https://headless-cms-59.example.com/spaces/space59/environments/master/entries/doc-59?access_token=cf_delivery_demo_59',
      extraConfig: { documentId: 'doc-59', singlePageOnly: true },
      headExtras: '<link rel="dns-prefetch" href="https://cdn.contentful.com">',
      jsonLd: {
        '@context': 'https://schema.org',
        '@type': 'TechArticle',
        headline: 'Zero-Trust Worker Deployment Guide',
        identifier: 'doc-59',
      },
      bodyHtml: `<article data-doc-id="doc-59"><p>Deploy edge workers with strict origin-pinning and mTLS.</p></article>`,
    }),
    twinBody: {
      sys: { id: 'doc-59', type: 'Entry' },
      fields: {
        title: 'Zero-Trust Worker Deployment Guide',
        slug: 'zero-trust-deployment',
        body: 'HEADLESS_CMS_SINGLE_DOC_59 — Deploy edge workers with strict origin-pinning and mTLS.',
      },
    },
    twinContentType: 'application/json; charset=utf-8',
    robotsTxt: buildRobotsTxt(),
    expectedTokens: ['Zero-Trust Worker Deployment Guide', 'doc-59', 'HEADLESS_CMS_SINGLE_DOC_59'],
    expectedFallbackTokens: ['Zero-Trust Worker Deployment Guide', 'doc-59'],
    expectedTwinTokens: ['Zero-Trust Worker Deployment Guide', 'HEADLESS_CMS_SINGLE_DOC_59'],
    expectedFields: { documentId: 'doc-59', title: 'Zero-Trust Worker Deployment Guide', singlePageOnly: true },
    isPageKey: true,
    guardrailNotes: 'Single-page document only via embedded delivery key; gated by allowPageKeyTwins.',
  },
  makeApiOrGovFixture({
    num: 60,
    slug: 'hubspot-cms',
    wave: '2B',
    category: 'H. Headless CMS Twins (U)',
    authMode: 'pub',
    host: 'hubspot-60.example.com',
    entryUrl: 'https://hubspot-60.example.com/resources/partner-directory',
    twinUrl: 'https://hubspot-60.example.com/_hcms/api/hubdb/v3/tables/partners_60/rows',
    title: 'Certified Partner Directory (HubDB)',
    summary: 'Public HubSpot CMS HubDB JSON rows and metadata.',
    recordId: 'HUBDB-6001',
    metaTags: { generator: 'HubSpot' },
    headExtras: '<script>window.__HUBDB_ENDPOINT__ = "/_hcms/api/hubdb/v3/tables/partners_60/rows";</script>',
    twinPayload: {
      total: 1,
      results: [{ id: '6001', values: { name: 'FrontRange Integrators', tier: 'Gold', region: 'US-West' } }],
    },
    guardrailNotes: 'Keyless public HubDB JSON tables & CMS metadata.',
  }),

  // ========================
  // I. Federal Law & Courts #61-#72 (Wave 2C)
  // ========================
  makeApiOrGovFixture({
    num: 61,
    slug: 'congress-gov',
    category: 'I. Federal Law & Courts',
    authMode: 'key: api.data.gov',
    host: 'api.congress.gov',
    entryUrl: 'https://www.congress.gov/bill/119th-congress/house-bill/100',
    twinUrl: 'https://api.congress.gov/v3/bill/119/hr/100?format=json',
    title: 'H.R.100 — Clean Energy Grid Modernization Act',
    summary: '119th Congress bill text, sponsors, and latest legislative action.',
    recordId: 'HR-119-100',
    twinPayload: {
      bill: {
        congress: 119,
        type: 'HR',
        number: '100',
        title: 'Clean Energy Grid Modernization Act',
        latestAction: { actionDate: '2026-10-12', text: 'Referred to House Energy and Commerce.' },
      },
    },
    guardrailNotes: 'Uses shared api-data-gov key helper (DATA_GOV_API_KEY / Vault); HTML fallback when unconfigured.',
  }),
  makeApiOrGovFixture({
    num: 62,
    slug: 'regulations-gov',
    category: 'I. Federal Law & Courts',
    authMode: 'key: api.data.gov',
    host: 'api.regulations.gov',
    entryUrl: 'https://www.regulations.gov/document/EPA-HQ-OAR-2026-0001-0001',
    twinUrl: 'https://api.regulations.gov/v4/documents/EPA-HQ-OAR-2026-0001-0001',
    title: 'EPA Clean Air Standards Proposed Rulemaking',
    summary: 'Federal Register rulemaking docket EPA-HQ-OAR-2026-0001 open for public comment.',
    recordId: 'EPA-HQ-OAR-2026-0001-0001',
    twinPayload: {
      data: {
        id: 'EPA-HQ-OAR-2026-0001-0001',
        type: 'documents',
        attributes: {
          title: 'EPA Clean Air Standards Proposed Rulemaking',
          docketId: 'EPA-HQ-OAR-2026-0001',
          agencyId: 'EPA',
          commentEndDate: '2026-12-15T23:59:59Z',
        },
      },
    },
    guardrailNotes: 'Uses shared api-data-gov key helper (DATA_GOV_API_KEY / Vault); zero key leaks.',
  }),
  makeApiOrGovFixture({
    num: 63,
    slug: 'courtlistener',
    category: 'I. Federal Law & Courts',
    authMode: 'key',
    host: 'www.courtlistener.com',
    entryUrl: 'https://www.courtlistener.com/docket/63001/united-states-v-acme/',
    twinUrl: 'https://www.courtlistener.com/api/rest/v4/dockets/63001/',
    title: 'United States v. Acme Telemetry Corp. (D. Colo.)',
    summary: 'RECAP archive federal docket #1:26-cv-00630.',
    recordId: 'CL-63001',
    twinPayload: {
      id: 63001,
      case_name: 'United States v. Acme Telemetry Corp.',
      docket_number: '1:26-cv-00630',
      court: 'cod',
      source: 'RECAP',
    },
    guardrailNotes: 'CourtListener REST API v4 via key helper; official handoff target for #64 PACER.',
  }),
  makeApiOrGovFixture({
    num: 64,
    slug: 'pacer-case-locator',
    category: 'I. Federal Law & Courts',
    authMode: 'html',
    host: 'pacer.uscourts.gov',
    entryUrl: 'https://pacer.uscourts.gov/find-case',
    twinUrl: null,
    title: 'Find a Case',
    summary: 'Locate federal appellate, district, and bankruptcy court cases using the PACER Case Locator.',
    recordId: 'PACER-64',
    bodyHtmlOverride: `<main><h1>Find a Case</h1><p>Locate federal appellate, district, and bankruptcy court cases using the PACER Case Locator (PACER-64).</p></main>`,
    extra: {
      handoffAdapter: 'courtlistener',
      loginUrl: 'https://pacer.login.uscourts.gov/csologin/login.jsf',
      domains: ['pcl.uscourts.gov', 'pacer.uscourts.gov', 'ecf.dcd.uscourts.gov', 'pacer.login.uscourts.gov'],
    },
    guardrailNotes: 'Public PACER info/case pages extracted via pacer_case_locator_html; login-gated pages classify as login_wall.',
  }),
  makeApiOrGovFixture({
    num: 65,
    slug: 'supremecourt-gov',
    category: 'I. Federal Law & Courts',
    authMode: 'html',
    host: 'www.supremecourt.gov',
    entryUrl: 'https://www.supremecourt.gov/opinions/25pdf/25-101_abcd.html',
    title: 'Supreme Court Slip Opinion — Docket No. 25-101',
    summary: 'October Term 2025 syllabus and majority opinion summary.',
    recordId: 'SCOTUS-25-101',
    metaTags: { CaseNumber: '25-101', Term: 'October Term 2025' },
    bodyHtmlOverride: `<table id="docketinfo"><tr><th>Docket</th><td>SCOTUS-25-101</td></tr></table>
    <section data-record-id="SCOTUS-25-101"><p>October Term 2025 syllabus and majority opinion summary.</p></section>`,
    guardrailNotes: 'Structured opinions/dockets/orders HTML; respects robots.txt.',
  }),
  makeApiOrGovFixture({
    num: 66,
    slug: 'uscode-house',
    category: 'I. Federal Law & Courts',
    authMode: 'html',
    host: 'uscode.house.gov',
    entryUrl: 'https://uscode.house.gov/view.xhtml?req=granuleid:USC-prelim-title17-section107',
    twinUrl: null,
    title: '17 U.S.C. § 107 — Limitations on exclusive rights: Fair use',
    summary: 'Statutory four-factor fair use framework in Title 17 of the United States Code.',
    recordId: 'USC-17-107',
    bodyHtmlOverride: `<div class="statutory-body-container"><p class="statutory-body">Statutory four-factor fair use framework in Title 17 of the United States Code (USC-17-107).</p></div>`,
    guardrailNotes: 'Keyless public US Code XHTML/HTML endpoints.',
  }),
  makeApiOrGovFixture({
    num: 67,
    slug: 'ecfr',
    category: 'I. Federal Law & Courts',
    authMode: 'pub',
    host: 'www.ecfr.gov',
    entryUrl: 'https://www.ecfr.gov/current/title-16/chapter-I/subchapter-C/part-312',
    twinUrl: 'https://www.ecfr.gov/api/search/v1/results?hierarchy%5Btitle%5D=16&hierarchy%5Bpart%5D=312&date=current&order=hierarchy&per_page=100',
    title: '16 CFR Part 312 — Children’s Online Privacy Protection Rule',
    summary: 'eCFR structure and search endpoints (disallowing /api/versioner/v1/full/* per robots.txt).',
    recordId: 'ECFR-16-312',
    twinPayload: {
      meta: { total_count: 1, description: 'title 16' },
      results: [
        {
          starts_on: '2026-11-01',
          type: 'Part',
          hierarchy: { title: '16', part: '312' },
          headings: {
            title: 'Title 16 — Commercial Practices',
            part: '16 CFR Part 312 — Children’s Online Privacy Protection Rule',
          },
          full_text_excerpt: 'eCFR structure and search endpoints (ECFR-16-312).',
        },
      ],
    },
    robotsTxt: buildRobotsTxt({
      disallow: ['/api/versioner/v1/full/'],
      allow: ['/api/versioner/v1/structure/', '/api/search/v1/', '/'],
    }),
    extra: {
      disallowedPaths: ['/api/versioner/v1/full/'],
      disallowedTwinUrl: 'https://www.ecfr.gov/api/versioner/v1/full/2026-11-01/title-16.xml',
      allowedSearchUrl: 'https://www.ecfr.gov/api/search/v1/results?query=312',
    },
    guardrailNotes: 'MUST honor robots.txt Disallow on /api/versioner/v1/full/*; use structure/search routes only.',
  }),
  makeApiOrGovFixture({
    num: 68,
    slug: 'state-legislatures',
    category: 'I. Federal Law & Courts',
    authMode: 'key',
    host: 'v3.openstates.org',
    entryUrl: 'https://openstates.org/co/bills/2026A/HB26-1042/',
    twinUrl: 'https://v3.openstates.org/bills/co/2026A/HB26-1042',
    title: 'Colorado HB26-1042 — Right to Repair Electronics',
    summary: 'State legislature bill status and sponsors via Open States v3 / LegiScan API.',
    recordId: 'CO-HB26-1042',
    twinPayload: {
      id: 'ocd-bill/68001',
      identifier: 'HB26-1042',
      title: 'Right to Repair Electronics',
      jurisdiction: { name: 'Colorado' },
    },
    guardrailNotes: 'Official LegiScan / Open States v3 API key helper.',
  }),
  makeApiOrGovFixture({
    num: 69,
    slug: 'municode',
    category: 'I. Federal Law & Courts',
    authMode: 'html',
    host: 'library.municode.com',
    entryUrl: 'https://library.municode.com/co/boulder/codes/municipal_code?nodeId=TIT7VEPA_CH7-5BI',
    twinUrl: null,
    title: 'Boulder Municipal Code Ch. 7-5 — Bicycles',
    summary: 'Municipal ordinance provisions governing e-bike trail access and lighting.',
    recordId: 'MUNI-CO-BOULDER-7-5',
    bodyHtmlOverride: `<h1 class="chunk-title">Boulder Municipal Code Ch. 7-5 — Bicycles</h1>
    <div class="chunk-content"><section class="chunk"><h2 class="section-title">MUNI-CO-BOULDER-7-5</h2><p>Municipal ordinance provisions governing e-bike trail access and lighting.</p></section></div>`,
    guardrailNotes: 'Keyless Municode public municipal code library HTML.',
  }),
  makeApiOrGovFixture({
    num: 70,
    slug: 'ecode360-general-code',
    category: 'I. Federal Law & Courts',
    authMode: 'html',
    host: 'ecode360.com',
    entryUrl: 'https://ecode360.com/7000100',
    title: 'eCode360 Zoning Code Section 120-14 — Solar Access',
    summary: 'Municipal zoning regulation HTML extracted from eCode360.',
    recordId: 'ECODE-7000100',
    guardrailNotes: 'Public eCode360 municipal code HTML extractor.',
  }),
  makeApiOrGovFixture({
    num: 71,
    slug: 'american-legal-publishing',
    category: 'I. Federal Law & Courts',
    authMode: 'html',
    host: 'codelibrary.amlegal.com',
    entryUrl: 'https://codelibrary.amlegal.com/codes/sanfrancisco/latest/sf_transportation/0-0-0-7101',
    title: 'San Francisco Transportation Code Art. 7 — Micromobility',
    summary: 'American Legal Publishing municipal code HTML section.',
    recordId: 'AMLEGAL-7101',
    guardrailNotes: 'Public American Legal Publishing HTML extractor.',
  }),
  makeApiOrGovFixture({
    num: 72,
    slug: 'state-court-portals',
    category: 'I. Federal Law & Courts',
    authMode: 'html',
    host: 'www.txcourts.gov',
    entryUrl: 'https://www.txcourts.gov/supreme/orders-opinions/',
    twinUrl: null,
    title: 'Supreme Court of Texas — Orders & Opinions',
    summary: 'Published opinions, weekly orders, and court announcements from the Supreme Court of Texas.',
    recordId: 'STATE-COURT-72',
    bodyHtmlOverride: `<main><h1>Supreme Court of Texas — Orders &amp; Opinions</h1><p>Published opinions, weekly orders, and court announcements from the Supreme Court of Texas (STATE-COURT-72).</p></main>`,
    extra: {
      domains: ['www.txcourts.gov', 'research.txcourts.gov'],
    },
    guardrailNotes: 'Public state court pages via state_court_portals_html; WAF/login gates classify honestly.',
  }),

  // ========================
  // J. Money, Elections & Contracts #73-#86 (Wave 2C)
  // ========================
  makeApiOrGovFixture({
    num: 73,
    slug: 'fec',
    category: 'J. Money, Elections & Contracts',
    authMode: 'key: api.data.gov',
    host: 'api.open.fec.gov',
    entryUrl: 'https://www.fec.gov/data/candidate/H0CO02123/',
    twinUrl: 'https://api.open.fec.gov/v1/candidate/H0CO02123/',
    title: 'FEC Candidate Summary H0CO02123',
    summary: 'Federal Election Commission campaign finance totals via OpenFEC v1.',
    recordId: 'H0CO02123',
    twinPayload: {
      results: [{ candidate_id: 'H0CO02123', name: 'DOE, JANE', party: 'DEM', state: 'CO', office: 'H' }],
    },
    guardrailNotes: 'Uses shared api-data-gov key helper (DATA_GOV_API_KEY / Vault).',
  }),
  makeApiOrGovFixture({
    num: 74,
    slug: 'senate-lda',
    category: 'J. Money, Elections & Contracts',
    authMode: 'pub/key',
    host: 'lda.senate.gov',
    entryUrl: 'https://lda.senate.gov/filings/public/filing/740001/',
    twinUrl: 'https://lda.senate.gov/api/v1/filings/740001/',
    title: 'Senate LDA Filing #740001 — Clean Grid Coalition',
    summary: 'Quarterly federal lobbying disclosure filing.',
    recordId: 'LDA-740001',
    guardrailNotes: 'Supports keyless public read and optional key for higher rate limits.',
  }),
  makeApiOrGovFixture({
    num: 75,
    slug: 'sam-gov',
    category: 'J. Money, Elections & Contracts',
    authMode: 'key',
    host: 'api.sam.gov',
    entryUrl: 'https://sam.gov/opp/sam-opp-75001/view',
    twinUrl: 'https://api.sam.gov/opportunities/v2/search?noticeid=sam-opp-75001',
    title: 'SAM.gov Solicitation — Edge Telemetry Modernization',
    summary: 'Federal contract opportunity notice for distributed sensor collection.',
    recordId: 'SAM-75001',
    guardrailNotes: 'Official SAM.gov API key helper.',
  }),
  makeApiOrGovFixture({
    num: 76,
    slug: 'grants-gov',
    category: 'J. Money, Elections & Contracts',
    authMode: 'pub',
    host: 'www.grants.gov',
    entryUrl: 'https://www.grants.gov/search-results-detail/357601',
    twinUrl: 'https://api.grants.gov/v1/api/fetchOpportunity',
    title: 'NSF Regional Innovation Engines Grant FOA-76',
    summary: 'Keyless Grants.gov public opportunity JSON summary.',
    recordId: 'GRANTS-357601',
    twinPayload: {
      errorcode: 0,
      data: {
        id: '357601',
        opportunityNumber: 'GRANTS-357601',
        opportunityTitle: 'NSF Regional Innovation Engines Grant FOA-76',
        owningAgencyCode: 'NSF',
        synopsis: {
          agencyName: 'National Science Foundation',
          postingDate: '2026-10-15',
          synopsisDesc: 'Keyless Grants.gov public opportunity JSON summary.',
        },
      },
    },
    guardrailNotes: 'Keyless public Grants.gov opportunity API.',
  }),
  makeApiOrGovFixture({
    num: 77,
    slug: 'fpds-sam-contract-awards',
    category: 'J. Money, Elections & Contracts',
    authMode: 'key',
    host: 'www.fpds.gov',
    entryUrl: 'https://www.fpds.gov/ezsearch/search.do?s=FPDS-77001',
    twinUrl: 'https://www.fpds.gov/ezsearch/FEEDS/ATOM?s=FPDS-77001',
    title: 'FPDS Contract Award PIID 140D0426F7701',
    summary: 'Federal procurement contract award Atom feed / contract awards API.',
    recordId: 'FPDS-77001',
    twinContentType: 'application/atom+xml; charset=utf-8',
    twinPayload: buildXmlFeed({
      format: 'atom',
      title: 'FPDS Contract Award Feed',
      link: 'https://www.fpds.gov/ezsearch/FEEDS/ATOM?s=FPDS-77001',
      items: [{ id: 'FPDS-77001', title: 'FPDS Contract Award PIID 140D0426F7701', summary: '$425,000 firm-fixed-price award' }],
    }),
    guardrailNotes: 'API key helper for SAM contract-awards / FPDS Atom feed.',
  }),
  makeApiOrGovFixture({
    num: 78,
    slug: 'treasury-fiscal-data',
    category: 'J. Money, Elections & Contracts',
    authMode: 'pub',
    host: 'api.fiscaldata.treasury.gov',
    entryUrl: 'https://fiscaldata.treasury.gov/datasets/debt-to-the-penny/',
    twinUrl: 'https://api.fiscaldata.treasury.gov/services/api/fiscal_service/v2/accounting/od/debt_to_penny?page[size]=1',
    title: 'U.S. Treasury Debt to the Penny Dataset',
    summary: 'Daily public debt outstanding from Fiscal Data REST API.',
    recordId: 'TREAS-7801',
    twinPayload: {
      data: [{ record_date: '2026-10-30', tot_pub_debt_out_amt: '36123456789012.34' }],
    },
    guardrailNotes: 'Keyless public Treasury Fiscal Data REST JSON API.',
  }),
  makeApiOrGovFixture({
    num: 79,
    slug: 'propublica-nonprofits',
    category: 'J. Money, Elections & Contracts',
    authMode: 'pub',
    host: 'projects.propublica.org',
    entryUrl: 'https://projects.propublica.org/nonprofits/organizations/521693387',
    twinUrl: 'https://projects.propublica.org/nonprofits/api/v2/organizations/521693387.json',
    title: 'ProPublica Nonprofit Explorer — EIN 52-1693387',
    summary: 'IRS Form 990 revenue, assets, and filing history.',
    recordId: 'EIN-521693387',
    twinPayload: {
      organization: { ein: 521693387, name: 'Demo Open Civic Foundation', state: 'DC', ntee_code: 'W30' },
    },
    guardrailNotes: 'Keyless ProPublica Nonprofit Explorer API v2 JSON.',
  }),
  makeApiOrGovFixture({
    num: 80,
    slug: 'irs-teos',
    category: 'J. Money, Elections & Contracts',
    authMode: 'pub',
    host: 'apps.irs.gov',
    entryUrl: 'https://apps.irs.gov/app/eos/details/800010001',
    twinUrl: 'https://apps.irs.gov/app/eos/allSearch?ein=800010001',
    title: 'IRS Tax Exempt Organization Search — 501(c)(3) Status',
    summary: 'Pub 78 / Form 990-N eligibility verification record.',
    recordId: 'TEOS-80001',
    twinPayload: {
      organizations: [
        {
          ein: '800010001',
          name: 'IRS Tax Exempt Organization Search — 501(c)(3) Status',
          city: 'Denver',
          state: 'CO',
          deductibilityStatus: 'PC',
        },
      ],
    },
    guardrailNotes: 'Keyless IRS Tax Exempt Organization Search public endpoints.',
  }),
  makeApiOrGovFixture({
    num: 81,
    slug: 'fdic-bankfind',
    category: 'J. Money, Elections & Contracts',
    authMode: 'pub',
    host: 'api.fdic.gov',
    entryUrl: 'https://www.fdic.gov/resources/resolutions/bank-failures/',
    twinUrl: 'https://api.fdic.gov/banks/failures?sort_by=FAILDATE&sort_order=DESC&limit=25',
    title: 'FDIC BankFind Institution CERT #3511',
    summary: 'Insured depository institution balance sheet and branch summary.',
    recordId: 'FDIC-3511',
    twinPayload: {
      data: [{ data: { CERT: 3511, NAME: 'First Civic National Bank', STALP: 'CO', ASSET: 4520000, FAILDATE: '2026-10-15' } }],
    },
    guardrailNotes: 'Keyless FDIC BankFind Suite JSON API.',
  }),
  makeApiOrGovFixture({
    num: 82,
    slug: 'ncua-credit-unions',
    category: 'J. Money, Elections & Contracts',
    authMode: 'pub',
    host: 'mapping.ncua.gov',
    entryUrl: 'https://mapping.ncua.gov/CreditUnionDetails/82001',
    twinUrl: 'https://mapping.ncua.gov/api/CreditUnionDetails/82001',
    title: 'NCUA Charter #82001 — Elevations Credit Union',
    summary: 'Federally insured credit union charter and branch metadata.',
    recordId: 'NCUA-82001',
    guardrailNotes: 'Keyless NCUA Credit Union lookup public JSON API.',
  }),
  makeApiOrGovFixture({
    num: 83,
    slug: 'finra-brokercheck',
    category: 'J. Money, Elections & Contracts',
    authMode: 'pub',
    host: 'api.brokercheck.finra.org',
    entryUrl: 'https://brokercheck.finra.org/individual/summary/810315',
    twinUrl: 'https://api.brokercheck.finra.org/search/individual/810315',
    title: 'Jane A. Advisor',
    summary: 'Summit Wealth Advisors LLC',
    recordId: '810315',
    twinPayload: {
      hits: {
        total: 1,
        hits: [
          {
            _source: {
              content: JSON.stringify({
                basicInformation: {
                  individualId: 810315,
                  firstName: 'Jane',
                  middleName: 'A.',
                  lastName: 'Advisor',
                  bcScope: 'Active',
                  iaScope: 'Active',
                  daysInIndustry: 4200,
                },
                currentEmployments: [{ firmId: 79, firmName: 'Summit Wealth Advisors LLC' }],
                disclosureFlag: 'N',
                examsCount: 3,
                registeredStates: [{ state: 'CA' }, { state: 'NY' }],
              }),
            },
          },
        ],
      },
    },
    extra: {
      domains: ['brokercheck.finra.org', 'api.brokercheck.finra.org'],
    },
    guardrailNotes: 'FINRA BrokerCheck public JSON API (same eTLD+1 finra.org) + HTML fallback.',
  }),
  makeApiOrGovFixture({
    num: 84,
    slug: 'cfpb-complaints',
    category: 'J. Money, Elections & Contracts',
    authMode: 'pub',
    host: 'www.consumerfinance.gov',
    entryUrl: 'https://www.consumerfinance.gov/data-research/consumer-complaints/search/detail/8400001',
    twinUrl: 'https://www.consumerfinance.gov/data-research/consumer-complaints/search/api/v1/8400001',
    title: 'CFPB Consumer Complaint #8400001',
    summary: 'Consumer Financial Protection Bureau complaint database narrative & resolution.',
    recordId: 'CFPB-8400001',
    guardrailNotes: 'Keyless CFPB Consumer Complaint Database public JSON API.',
  }),
  makeApiOrGovFixture({
    num: 85,
    slug: 'opencorporates',
    category: 'J. Money, Elections & Contracts',
    authMode: 'key',
    host: 'api.opencorporates.com',
    entryUrl: 'https://opencorporates.com/companies/us_co/2026100085',
    twinUrl: 'https://api.opencorporates.com/v0.4/companies/us_co/2026100085',
    title: 'OpenCorporates — Front Range Robotics Inc. (us_co)',
    summary: 'Corporate registry entity status, incorporation date, and registered agent.',
    recordId: 'US_CO-2026100085',
    guardrailNotes: 'Official OpenCorporates API v0.4 via key helper.',
  }),
  makeApiOrGovFixture({
    num: 86,
    slug: 'state-sos-business',
    category: 'J. Money, Elections & Contracts',
    authMode: 'html/pub',
    host: 'bizfileonline.sos.ca.gov',
    entryUrl: 'https://bizfileonline.sos.ca.gov/search/business/8600001',
    twinUrl: 'https://bizfileonline.sos.ca.gov/api/Records/businesssearch/8600001',
    title: 'California SOS Entity #C8600001 — Pacific Trail Works LLC',
    summary: 'State Secretary of State business entity active standing record.',
    recordId: 'SOS-8600001',
    robotsTxt: buildRobotsTxt({ crawlDelay: 2 }),
    guardrailNotes: 'Respects robots.txt and rate limits across DE, CA bizfile, TX, FL Sunbiz.',
  }),

  // ========================
  // K. Economy & Statistics #87-#94 (Wave 2C)
  // ========================
  makeApiOrGovFixture({
    num: 87,
    slug: 'fred',
    category: 'K. Economy & Statistics',
    authMode: 'key',
    host: 'api.stlouisfed.org',
    entryUrl: 'https://fred.stlouisfed.org/series/CPIAUCSL',
    twinUrl: 'https://api.stlouisfed.org/fred/series/observations?series_id=CPIAUCSL&file_type=json',
    title: 'FRED Series CPIAUCSL — Consumer Price Index',
    summary: 'St. Louis Fed economic time series with HTML fallback when key unconfigured.',
    recordId: 'CPIAUCSL',
    twinPayload: {
      seriess: [{ id: 'CPIAUCSL', title: 'Consumer Price Index for All Urban Consumers' }],
      observations: [{ date: '2026-10-01', value: '316.42' }],
    },
    guardrailNotes: 'API key helper + clean HTML/JSON-LD fallback when FRED API key is absent.',
  }),
  makeApiOrGovFixture({
    num: 88,
    slug: 'bls',
    category: 'K. Economy & Statistics',
    authMode: 'pub/key',
    host: 'api.bls.gov',
    entryUrl: 'https://api.bls.gov/publicAPI/v1/timeseries/data/LNS14000000',
    twinUrl: null,
    title: 'BLS Series LNS14000000 — National Unemployment Rate',
    summary: 'Supports keyless v1 and API-keyed v2 BLS Public Data API.',
    recordId: 'LNS14000000',
    entryBody: {
      status: 'REQUEST_SUCCEEDED',
      Results: { series: [{ seriesID: 'LNS14000000', data: [{ year: '2026', period: 'M10', value: '4.1' }] }] },
    },
    guardrailNotes: 'Dual pub/key: works keyless on v1 and upgrades to v2 when key provided.',
  }),
  makeApiOrGovFixture({
    num: 89,
    slug: 'bea',
    category: 'K. Economy & Statistics',
    authMode: 'key',
    host: 'apps.bea.gov',
    entryUrl: 'https://apps.bea.gov/api/data?method=GetData&DatasetName=NIPA&TableName=T10101&ResultFormat=JSON',
    twinUrl: null,
    title: 'BEA NIPA Table T10101 — Real GDP Growth',
    summary: 'Bureau of Economic Analysis Data API (UserID key).',
    recordId: 'BEA-NIPA-T10101',
    entryBody: {
      BEAAPI: {
        Results: {
          Statistic: 'BEA NIPA Table T10101 — Real GDP Growth',
          Data: [
            {
              TableName: 'T10101',
              LineDescription: 'Gross Domestic Product (BEA-NIPA-T10101)',
              TimePeriod: '2026Q3',
              DataValue: '2.8',
              CL_UNIT: 'Percent change',
            },
          ],
        },
      },
    },
    guardrailNotes: 'Official BEA UserID API key via key helper.',
  }),
  makeApiOrGovFixture({
    num: 90,
    slug: 'census',
    category: 'K. Economy & Statistics',
    authMode: 'pub/key',
    host: 'api.census.gov',
    entryUrl: 'https://api.census.gov/data/2024/acs/acs5?get=NAME,B01003_001E&for=state:08',
    twinUrl: null,
    title: 'US Census ACS 5-Year Population — Colorado (FIPS 08)',
    summary: 'Keyless low-volume Census API with optional key support.',
    recordId: 'CENSUS-ACS-08',
    entryBody: [
      ['NAME', 'B01003_001E', 'state'],
      ['Colorado', '5914181', '08'],
    ],
    guardrailNotes: 'Keyless low-volume or optional API key via key helper.',
  }),
  makeApiOrGovFixture({
    num: 91,
    slug: 'eia',
    category: 'K. Economy & Statistics',
    authMode: 'key',
    host: 'api.eia.gov',
    entryUrl: 'https://api.eia.gov/v2/electricity/retail-sales/data/?frequency=monthly',
    twinUrl: null,
    title: 'EIA Open Data v2 — US Retail Electricity Sales',
    summary: 'Energy Information Administration generation & retail price series.',
    recordId: 'EIA-ELEC-91',
    entryBody: {
      response: {
        total: 1,
        frequency: 'monthly',
        data: [
          {
            period: '2026-09',
            'area-name': 'Colorado',
            'series-description': 'EIA-ELEC-91 Retail Electricity Sales',
            value: '4850',
            units: 'million kilowatthours',
          },
        ],
      },
    },
    guardrailNotes: 'Official EIA Open Data API v2 key helper.',
  }),
  makeApiOrGovFixture({
    num: 92,
    slug: 'usda-nass-fdc',
    category: 'K. Economy & Statistics',
    authMode: 'key',
    host: 'api.nal.usda.gov',
    entryUrl: 'https://api.nal.usda.gov/fdc/v1/food/171077',
    twinUrl: null,
    title: 'USDA FoodData Central #171077 — Oats, Raw',
    summary: 'USDA NASS QuickStats & FoodData Central nutrient/crop API.',
    recordId: 'FDC-171077',
    entryBody: {
      fdcId: 171077,
      description: 'USDA FoodData Central #171077 — Oats, Raw',
      dataType: 'SR Legacy',
      publicationDate: '2026-10-01',
      foodNutrients: [{ nutrient: { name: 'Protein', unitName: 'g' }, amount: 16.9 }],
    },
    guardrailNotes: 'Official USDA NASS / FDC API key helper.',
  }),
  makeApiOrGovFixture({
    num: 93,
    slug: 'college-scorecard',
    category: 'K. Economy & Statistics',
    authMode: 'key: api.data.gov',
    host: 'api.data.gov',
    entryUrl: 'https://api.data.gov/ed/collegescorecard/v1/schools?id=126614',
    twinUrl: null,
    title: 'College Scorecard — University of Colorado Boulder (126614)',
    summary: 'Department of Education tuition, graduation rate, and earnings metrics.',
    recordId: 'UNITID-126614',
    entryBody: {
      metadata: { total: 1 },
      results: [{ id: 126614, 'school.name': 'University of Colorado Boulder', 'school.city': 'Boulder', 'school.state': 'CO' }],
    },
    guardrailNotes: 'Uses shared api-data-gov key helper (DATA_GOV_API_KEY / Vault).',
  }),
  makeApiOrGovFixture({
    num: 94,
    slug: 'nces-ipeds',
    category: 'K. Economy & Statistics',
    authMode: 'pub',
    host: 'educationdata.urban.org',
    entryUrl: 'https://educationdata.urban.org/api/v1/college-university/ipeds/directory/2023/?unitid=126614',
    twinUrl: null,
    title: 'NCES IPEDS Directory — UNITID 126614',
    summary: 'Keyless Urban Institute Education Data API for IPEDS institutional characteristics.',
    recordId: 'IPEDS-126614',
    entryBody: {
      count: 1,
      results: [{ unitid: 126614, inst_name: 'University of Colorado Boulder', city: 'Boulder', state_abbr: 'CO', year: 2023 }],
    },
    guardrailNotes: 'Keyless public Education Data JSON API.',
  }),

  // ========================
  // L. Health & Healthcare #95-#100 (Wave 2C)
  // ========================
  makeApiOrGovFixture({
    num: 95,
    slug: 'nppes-npi',
    category: 'L. Health & Healthcare',
    authMode: 'pub',
    host: 'npiregistry.cms.hhs.gov',
    entryUrl: 'https://npiregistry.cms.hhs.gov/provider-view/1234567893',
    twinUrl: 'https://npiregistry.cms.hhs.gov/api/?number=1234567893&version=2.1',
    title: 'NPPES NPI Registry — NPI #1234567893',
    summary: 'CMS National Provider Identifier taxonomy and practice location JSON.',
    recordId: 'NPI-1234567893',
    twinPayload: {
      result_count: 1,
      results: [{ number: '1234567893', enumeration_type: 'NPI-1', basic: { first_name: 'ALEX', last_name: 'RIVERA' } }],
    },
    guardrailNotes: 'Keyless NPPES NPI Registry API v2.1 JSON.',
  }),
  makeApiOrGovFixture({
    num: 96,
    slug: 'cms-data',
    category: 'L. Health & Healthcare',
    authMode: 'pub',
    host: 'data.cms.gov',
    entryUrl: 'https://data.cms.gov/provider-data/dataset/xubh-q36u',
    twinUrl: 'https://data.cms.gov/provider-data/api/1/metastore/schemas/dataset/items/xubh-q36u',
    title: 'CMS Hospital General Information Dataset',
    summary: 'CMS Provider Data / DKAN JSON dataset query.',
    recordId: 'CMS-XUBH-Q36U',
    twinPayload: {
      identifier: 'xubh-q36u',
      title: 'CMS Hospital General Information Dataset',
      description: 'CMS Provider Data / DKAN JSON dataset query (CMS-XUBH-Q36U).',
      modified: '2026-10-15',
      publisher: { name: 'Centers for Medicare & Medicaid Services' },
    },
    guardrailNotes: 'Keyless public CMS Provider/Dataset API.',
  }),
  makeApiOrGovFixture({
    num: 97,
    slug: 'dailymed',
    category: 'L. Health & Healthcare',
    authMode: 'pub',
    host: 'dailymed.nlm.nih.gov',
    entryUrl: 'https://dailymed.nlm.nih.gov/dailymed/drugInfo.cfm?setid=97001a2b-3c4d-5e6f-7a8b-9c0d1e2f3a4b',
    twinUrl: 'https://dailymed.nlm.nih.gov/dailymed/services/v2/spls/97001a2b-3c4d-5e6f-7a8b-9c0d1e2f3a4b.xml',
    title: 'DailyMed SPL — Acetaminophen 500mg Tablet',
    summary: 'NLM DailyMed Structured Product Labeling REST API v2.',
    recordId: 'SPL-97001',
    twinContentType: 'application/xml; charset=utf-8',
    twinPayload: `<?xml version="1.0" encoding="UTF-8"?>
<document xmlns="urn:hl7-org:v3">
  <title>DailyMed SPL — Acetaminophen 500mg Tablet</title>
  <setId root="97001a2b-3c4d-5e6f-7a8b-9c0d1e2f3a4b"/>
  <effectiveTime value="20261015"/>
  <versionNumber value="1"/>
  <author><assignedEntity><representedOrganization><name>EdgePharma Labs</name></representedOrganization></assignedEntity></author>
  <component><structuredBody><component><section><title>INDICATIONS AND USAGE</title><text>Temporarily relieves minor aches and pains (SPL-97001).</text></section></component></structuredBody></component>
</document>`,
    guardrailNotes: 'Keyless NLM DailyMed SPL REST API v2 JSON/XML.',
  }),
  makeApiOrGovFixture({
    num: 98,
    slug: 'rxnorm-rxnav',
    category: 'L. Health & Healthcare',
    authMode: 'pub',
    host: 'rxnav.nlm.nih.gov',
    entryUrl: 'https://rxnav.nlm.nih.gov/REST/rxcui/198440/properties.json',
    twinUrl: null,
    title: 'RxNav Concept RxCUI 198440 — Acetaminophen 500 MG Oral Tablet',
    summary: 'NLM RxNorm normalized drug identifier and ingredient relations.',
    recordId: 'RXCUI-198440',
    entryBody: {
      properties: { rxcui: '198440', name: 'Acetaminophen 500 MG Oral Tablet', tty: 'SCD' },
    },
    guardrailNotes: 'Keyless NLM RxNav / RxNorm REST API.',
  }),
  makeApiOrGovFixture({
    num: 99,
    slug: 'medlineplus',
    category: 'L. Health & Healthcare',
    authMode: 'pub',
    host: 'wsearch.nlm.nih.gov',
    entryUrl: 'https://wsearch.nlm.nih.gov/ws/query?db=healthTopics&term=hypertension',
    twinUrl: null,
    title: 'MedlinePlus Health Topic — High Blood Pressure',
    summary: 'NIH National Library of Medicine MedlinePlus Web Service XML/JSON.',
    recordId: 'MPLUS-9901',
    entryContentType: 'application/xml; charset=utf-8',
    entryBody: `<?xml version="1.0" encoding="UTF-8"?>
<nlmSearchResult>
  <term>hypertension</term>
  <count>1</count>
  <document url="https://medlineplus.gov/hypertension.html">
    <content name="title">MedlinePlus Health Topic — High Blood Pressure</content>
    <content name="organizationName">National Library of Medicine</content>
    <content name="FullSummary">NIH National Library of Medicine MedlinePlus Web Service XML/JSON (MPLUS-9901).</content>
  </document>
</nlmSearchResult>`,
    guardrailNotes: 'Keyless NLM MedlinePlus Connect / Web Service XML/JSON.',
  }),
  makeApiOrGovFixture({
    num: 100,
    slug: 'cdc-wonder-healthdata',
    category: 'L. Health & Healthcare',
    authMode: 'pub',
    host: 'data.cdc.gov',
    entryUrl: 'https://data.cdc.gov/resource/100a-100b.json?$limit=1',
    twinUrl: null,
    title: 'CDC Public Health Surveillance Dataset 100a-100b',
    summary: 'CDC / HealthData.gov Socrata/DKAN JSON preset (distinct from generic socrata.yaml).',
    recordId: 'CDC-100A-100B',
    entryBody: [
      {
        week_ending: '2026-10-24',
        jurisdiction: 'United States',
        percent_visits: '2.1',
        record_id: 'CDC-100A-100B',
      },
    ],
    guardrailNotes: 'Coordinates domain claims cleanly with generic Wave 1 socrata.yaml.',
  }),
];

export const FIXTURES_1_TO_100_BY_NUM = Object.fromEntries(
  FIXTURES_1_TO_100.map((item) => [item.num, item]),
);

export const FIXTURES_1_TO_100_BY_SLUG = Object.fromEntries(
  FIXTURES_1_TO_100.map((item) => [item.slug, item]),
);
