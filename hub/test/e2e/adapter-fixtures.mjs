// Made-up pages and API replies of real sites, and the code that puts them on the test router.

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

function makeCommerceFixture({
  slug,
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
    slug,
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
  };
}

function makeSearchFixture({
  slug,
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
    slug,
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
  };
}

function makeReviewsFixture({
  slug,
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
    slug,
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
          reviews: [{ id: `rev-1`, author: reviewAuthor, rating, text: reviewBody }],
        })
      : null,
    twinContentType: twinUrl ? 'application/json; charset=utf-8' : null,
    robotsTxt: buildRobotsTxt(),
    expectedTokens: twinMarker ? [productName, reviewAuthor, twinMarker] : [productName, reviewAuthor],
    expectedFallbackTokens: [productName, reviewAuthor],
    expectedTwinTokens: twinMarker ? [productName, reviewAuthor, twinMarker] : [productName, reviewAuthor],
    expectedFields: { productName, rating, reviewCount: 1, author: reviewAuthor },
  };
}

function makeLocatorFixture({
  slug,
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
            id: `loc-1`,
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
    slug,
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
  };
}

function makeApiOrGovFixture({
  slug,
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
    slug,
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
    ...extra,
  };
}

function makeEntry({
  slug,
  category,
  authMode,
  host,
  entryUrl,
  twinUrl = null,
  title,
  summary,
  recordId,
  htmlBody = null,
  twinBody = null,
  twinContentType = 'application/json; charset=utf-8',
  robotsTxt = null,
  expectedTokens = null,
  expectedFields = null,
  extra = {},
}) {
  const jsonLd = {
    '@context': 'https://schema.org',
    '@type': 'WebPage',
    name: title,
    identifier: recordId,
    description: summary,
  };
  const resolvedHtml =
    htmlBody ??
    buildHtmlWithJsonLd({
      title,
      description: summary,
      url: entryUrl,
      jsonLd,
      bodyHtml: `<section data-adapter="${slug}" data-record-id="${recordId}"><p>${summary}</p></section>`,
    });
  const resolvedTwin =
    twinBody !== null
      ? twinBody
      : twinUrl
        ? { id: recordId, slug, title, summary, updatedAt: '2026-11-01T00:00:00Z' }
        : null;

  return {
    id: slug,
    slug,
    category,
    authMode,
    host,
    entryUrl,
    twinUrl,
    htmlBody: resolvedHtml,
    twinBody: resolvedTwin,
    twinContentType: twinUrl ? twinContentType : null,
    robotsTxt: robotsTxt ?? buildRobotsTxt(),
    expectedTokens: expectedTokens ?? [title, recordId],
    expectedFields: expectedFields ?? { id: recordId, title, summary },
    ...extra,
  };
}

function makeLargeSite({
  id,
  domains,
  host,
  entryUrl,
}) {
  return {
    id,
    domains,
    host,
    entryUrl,
    htmlBody: buildHtmlWithJsonLd({
      title: `${id} Forbidden Origin Decoy`,
      description: 'Must not be fetched.',
      url: entryUrl,
      bodyHtml: `<p data-detect-only="${id}">Must not be fetched or scraped.</p>`,
    }),
    robotsTxt: buildRobotsTxt(),
    bannedEndpoints: [],
  };
}

// Sites that were once refused before any request.
export const LARGE_SITES = [
  makeLargeSite({
    id: 'amazon',
    domains: ['amazon.com', 'www.amazon.com'],
    host: 'www.amazon.com',
    entryUrl: 'https://www.amazon.com/dp/B0DEMO1001',
  }),
  makeLargeSite({
    id: 'linkedin',
    domains: ['linkedin.com', 'www.linkedin.com'],
    host: 'www.linkedin.com',
    entryUrl: 'https://www.linkedin.com/in/demo-engineer-01',
  }),
  makeLargeSite({
    id: 'indeed',
    domains: ['indeed.com', 'www.indeed.com'],
    host: 'www.indeed.com',
    entryUrl: 'https://www.indeed.com/viewjob?jk=demoindeed01',
  }),
  makeLargeSite({
    id: 'glassdoor',
    domains: ['glassdoor.com', 'www.glassdoor.com'],
    host: 'www.glassdoor.com',
    entryUrl: 'https://www.glassdoor.com/Overview/Working-at-EdgeFetch-EI_IE1001.htm',
  }),
  makeLargeSite({
    id: 'zillow',
    domains: ['zillow.com', 'www.zillow.com'],
    host: 'www.zillow.com',
    entryUrl: 'https://www.zillow.com/homedetails/123-Main-St-Boulder-CO-80302/13199999_zpid/',
  }),
  makeLargeSite({
    id: 'facebook',
    domains: ['facebook.com', 'www.facebook.com', 'fb.com'],
    host: 'www.facebook.com',
    entryUrl: 'https://www.facebook.com/MetaOpenSource',
  }),
  makeLargeSite({
    id: 'instagram',
    domains: ['instagram.com', 'www.instagram.com'],
    host: 'www.instagram.com',
    entryUrl: 'https://www.instagram.com/nasa/',
  }),
  makeLargeSite({
    id: 'x-twitter',
    domains: ['x.com', 'twitter.com', 'www.x.com'],
    host: 'x.com',
    entryUrl: 'https://x.com/cloudflare/status/1900000000000000001',
  }),
  makeLargeSite({
    id: 'tiktok',
    domains: ['tiktok.com', 'www.tiktok.com'],
    host: 'www.tiktok.com',
    entryUrl: 'https://www.tiktok.com/@edgefetch/video/7400000000000000001',
  }),
  makeLargeSite({
    id: 'yelp-html',
    domains: ['yelp.com', 'www.yelp.com'],
    host: 'www.yelp.com',
    entryUrl: 'https://www.yelp.com/biz/boulder-creek-roastery-boulder',
  }),
];

const adapterFixtures = [
  makeCommerceFixture({
    slug: 'ecwid',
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
  }),
  makeCommerceFixture({
    slug: 'medusa',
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
  }),
  makeSearchFixture({
    slug: 'algolia',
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
  }),
  makeReviewsFixture({
    slug: 'bazaarvoice',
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
  }),
  makeReviewsFixture({
    slug: 'yotpo',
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
  }),
  makeLocatorFixture({
    slug: 'yext-locator',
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
  }),
  makeApiOrGovFixture({
    slug: 'aem',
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
  }),
  {
    id: 'headless-cms-delivery',
    slug: 'headless-cms-delivery',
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
  },
  makeApiOrGovFixture({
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
  }),
  makeApiOrGovFixture({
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
  }),
  makeApiOrGovFixture({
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
      loginUrl: 'https://pacer.login.uscourts.gov/csologin/login.jsf',
      domains: ['pcl.uscourts.gov', 'pacer.uscourts.gov', 'ecf.dcd.uscourts.gov', 'pacer.login.uscourts.gov'],
    },
  }),
  makeApiOrGovFixture({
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
  }),
  makeApiOrGovFixture({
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
  }),
  makeApiOrGovFixture({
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
  }),
  makeEntry({
    slug: 'weather-gov',
    category: 'M. Science, Weather & Places',
    authMode: 'pub',
    host: 'api.weather.gov',
    entryUrl: 'https://api.weather.gov/points/40.015,-105.2705',
    twinUrl: 'https://api.weather.gov/points/40.015,-105.2705',
    title: 'NWS Boulder Forecast Point (40.015, -105.2705)',
    summary: 'National Weather Service gridpoints, forecast, and active weather alerts.',
    recordId: 'NWS-BOU-102',
    twinBody: {
      properties: {
        gridId: 'BOU',
        cwa: 'BOU',
        gridX: 52,
        gridY: 75,
        forecast: 'https://api.weather.gov/gridpoints/BOU/52,75/forecast',
        relativeLocation: { properties: { city: 'Boulder', state: 'CO' } },
      },
    },
    expectedTokens: ['BOU', 'Boulder'],
    expectedFields: { gridId: 'BOU', city: 'Boulder', state: 'CO' },
    extra: {
      requiresUserAgent: true,
      htmlUrl: 'https://forecast.weather.gov/MapClick.php?lat=40.015&lon=-105.2705',
      alertsUrl: 'https://api.weather.gov/alerts/active?area=CO',
    },
  }),
  makeEntry({
    slug: 'nps',
    category: 'M. Science, Weather & Places',
    authMode: 'key: api.data.gov',
    host: 'developer.nps.gov',
    entryUrl: 'https://www.nps.gov/romo/index.htm',
    twinUrl: 'https://developer.nps.gov/api/v1/parks?parkCode=romo',
    title: 'Rocky Mountain National Park (ROMO)',
    summary: 'National Park Service API v1 park alerts, visitor centers, and campgrounds.',
    recordId: 'NPS-ROMO',
    twinBody: {
      total: '1',
      data: [{ id: 'NPS-ROMO', fullName: 'Rocky Mountain National Park', parkCode: 'romo', states: 'CO' }],
    },
  }),
  makeEntry({
    slug: 'openstreetmap',
    category: 'M. Science, Weather & Places',
    authMode: 'pub',
    host: 'nominatim.openstreetmap.org',
    entryUrl: 'https://nominatim.openstreetmap.org/search?q=Boulder+CO&format=jsonv2&limit=1',
    twinUrl: 'https://nominatim.openstreetmap.org/search?q=Boulder+CO&format=jsonv2&limit=1',
    title: 'OpenStreetMap Nominatim — Boulder, Colorado',
    summary: 'Nominatim geocoder and Overpass API query with strict 1 req/s pacing.',
    recordId: 'OSM-BOULDER-114',
    twinBody: [
      { place_id: 114001, osm_type: 'relation', osm_id: 132456, display_name: 'Boulder, Boulder County, Colorado, United States', lat: '40.0149856', lon: '-105.2705456' },
    ],
    expectedTokens: ['Boulder', '132456'],
    expectedFields: { osmId: '132456', displayName: 'Boulder, Boulder County, Colorado, United States' },
    extra: {
      minIntervalMs: 1000,
      requiresUserAgent: true,
      htmlUrl: 'https://www.openstreetmap.org/relation/132456',
      overpassUrl: 'https://overpass-api.de/api/interpreter',
    },
  }),
  makeEntry({
    slug: 'bestbuy',
    category: 'P. US Retailers & Feeds',
    authMode: 'key',
    host: 'api.bestbuy.com',
    entryUrl: 'https://www.bestbuy.com/site/demo-oled-monitor/6500131.p',
    twinUrl: 'https://api.bestbuy.com/v1/products/6500131.json',
    title: 'ProView 32in 4K OLED Studio Monitor',
    summary: 'Best Buy Products API pricing, SKU, and availability.',
    recordId: 'BBY-6500131',
  }),
  makeEntry({
    slug: 'target',
    category: 'P. US Retailers & Feeds',
    authMode: 'html',
    host: 'www.target.com',
    entryUrl: 'https://www.target.com/p/ceramic-pour-over-dripper/-/A-89136001',
    twinUrl: null,
    title: 'Ceramic Pour-Over Coffee Dripper',
    summary: 'Target product page extracted via target_html (Product JSON-LD + SSR HTML); redsky endpoints never twin-fetched.',
    recordId: 'TGT-89136001',
    htmlBody: buildHtmlWithJsonLd({
      title: 'Ceramic Pour-Over Coffee Dripper',
      description: 'Matte stoneware pour-over cone compatible with #2 paper filters.',
      url: 'https://www.target.com/p/ceramic-pour-over-dripper/-/A-89136001',
      jsonLd: {
        '@context': 'https://schema.org',
        '@type': 'Product',
        name: 'Ceramic Pour-Over Coffee Dripper',
        sku: 'TGT-89136001',
        brand: { '@type': 'Brand', name: 'Threshold' },
        offers: { '@type': 'Offer', price: '19.99', priceCurrency: 'USD' },
      },
      bodyHtml: `<section data-tcin="89136001" data-decoy-redsky="https://redsky.target.com/redsky_aggregations/v1/web/pdp_client_v1?tcin=89136001">
        <p>Price: $19.99</p>
      </section>`,
    }),
    extra: {
      bannedEndpoints: ['/redsky_aggregations/'],
      domains: ['target.com', 'www.target.com', 'redsky.target.com'],
    },
  }),
  makeEntry({
    slug: 'medium',
    category: 'Q. US News & Publishing (U)',
    authMode: 'pub',
    host: 'medium.com',
    entryUrl: 'https://medium.com/@edgefetch/streaming-wasm-extractors-153001',
    twinUrl: 'https://medium.com/@edgefetch/streaming-wasm-extractors-153001?format=json',
    title: 'Zero-Allocation Streaming WASM Extractors',
    summary: 'Medium ?format=json twin with anti-XSSI prefix ])}while(1);</x>.',
    recordId: 'MED-153001',
    twinContentType: 'application/json; charset=utf-8',
    twinBody: `])}while(1);</x>${JSON.stringify({
      success: true,
      payload: {
        references: {
          User: {
            'user-153': {
              userId: 'user-153',
              name: 'EdgeFetch Engineering',
              username: 'edgefetch',
            },
          },
        },
        value: {
          id: '153001',
          creatorId: 'user-153',
          title: 'Zero-Allocation Streaming WASM Extractors',
          creator: { name: 'EdgeFetch Engineering' },
          content: {
            bodyModel: {
              paragraphs: [
                { type: 1, text: 'Stripping the Medium anti-XSSI prefix safely inside Go.' },
              ],
            },
          },
        },
      },
    })}`,
    extra: {
      antiXssiPrefix: '])}while(1);</x>',
    },
  }),
  makeEntry({
    slug: 'brightcove',
    category: 'R. Video',
    authMode: 'page-key',
    host: 'players.brightcove.net',
    entryUrl: 'https://players.brightcove.net/1590015901/default_default/index.html?videoId=634159001',
    twinUrl: 'https://edge.api.brightcove.com/playback/v1/accounts/1590015901/videos/634159001',
    title: 'Brightcove Keynote Stream — Edge Telemetry',
    summary: 'Brightcove Playback API gated by embedded policy key (allowPageKeyTwins).',
    recordId: 'BC-634159001',
    htmlBody: buildPageKeyHtml({
      title: 'Brightcove Keynote Stream — Edge Telemetry',
      url: 'https://players.brightcove.net/1590015901/default_default/index.html?videoId=634159001',
      provider: 'brightcove',
      appId: '1590015901',
      apiKey: 'BCpkADawqM_demo_policy_key_159',
      endpoint: 'https://edge.api.brightcove.com/playback/v1/accounts/1590015901/videos/634159001',
      jsonLd: {
        '@context': 'https://schema.org',
        '@type': 'VideoObject',
        name: 'Brightcove Keynote Stream — Edge Telemetry',
        identifier: 'BC-634159001',
        duration: 'PT12M30S',
      },
      bodyHtml: `<video-js data-account="1590015901" data-video-id="634159001"></video-js>`,
    }),
    twinBody: {
      id: '634159001',
      account_id: '1590015901',
      name: 'Brightcove Keynote Stream — Edge Telemetry',
      description: 'BRIGHTCOVE_PAGE_KEY_TWIN_159 — Brightcove Playback API response.',
      duration: 750000,
    },
    expectedTokens: ['Brightcove Keynote Stream — Edge Telemetry', '634159001'],
    extra: {
      expectedFallbackTokens: ['Brightcove Keynote Stream — Edge Telemetry', '634159001'],
      expectedTwinTokens: ['Brightcove Keynote Stream — Edge Telemetry', 'BRIGHTCOVE_PAGE_KEY_TWIN_159'],
    },
  }),
  makeEntry({
    slug: 'yelp-fusion',
    category: 'U. Local & Events',
    authMode: 'key',
    host: 'api.yelp.com',
    entryUrl: 'https://api.yelp.com/v3/businesses/boulder-roastery-183',
    twinUrl: 'https://api.yelp.com/v3/businesses/search?term=coffee&location=Boulder,CO',
    title: 'Yelp Fusion API v3 — Boulder Coffee Roasters',
    summary: 'Official Yelp Fusion v3 API with mandatory 24h max cache TTL (never scrape yelp.com HTML).',
    recordId: 'YELP-FUSION-183',
    twinBody: {
      total: 1,
      businesses: [{ id: 'boulder-roastery-183', name: 'Boulder Creek Roastery', rating: 4.8, review_count: 214 }],
    },
    extra: {
      entryContentType: 'application/json; charset=utf-8',
      entryBody: {
        id: 'boulder-roastery-183',
        alias: 'boulder-roastery-183',
        name: 'Boulder Creek Roastery',
        rating: 4.8,
        review_count: 214,
        url: 'https://www.yelp.com/biz/boulder-roastery-183',
        location: { city: 'Boulder', state: 'CO', country: 'US' },
      },
      maxCacheTtlMs: 86_400_000,
      maxCacheTtlSeconds: 86400,
    },
  }),
  makeEntry({
    slug: 'eventbrite',
    category: 'U. Local & Events',
    authMode: 'key/html',
    host: 'www.eventbrite.com',
    entryUrl: 'https://www.eventbrite.com/e/front-range-gravel-summit-tickets-186001',
    twinUrl: null,
    title: 'Front Range Gravel Summit 2026',
    summary: 'Eventbrite API when key present, falling back to Event JSON-LD HTML.',
    recordId: 'EB-186001',
    htmlBody: buildHtmlWithJsonLd({
      title: 'Front Range Gravel Summit 2026',
      description: 'Annual endurance cycling and route planning conference in Boulder, CO.',
      url: 'https://www.eventbrite.com/e/front-range-gravel-summit-tickets-186001',
      jsonLd: {
        '@context': 'https://schema.org',
        '@type': 'Event',
        name: 'Front Range Gravel Summit 2026',
        startDate: '2026-11-15T09:00:00-07:00',
        location: { '@type': 'Place', name: 'Boulder Theater' },
      },
      bodyHtml: `<section data-event-id="EB-186001"><p>Event ID: EB-186001 at Boulder Theater</p></section>`,
    }),
    extra: {
      apiTwinUrl: 'https://www.eventbriteapi.com/v3/events/186001/',
    },
    expectedTokens: ['Front Range Gravel Summit 2026', 'Boulder Theater'],
  }),
  makeEntry({
    slug: 'dining-reservations',
    category: 'U. Local & Events',
    authMode: 'html',
    host: 'www.opentable.com',
    entryUrl: 'https://www.opentable.com/r/gary-danko-san-francisco',
    twinUrl: null,
    title: 'Gary Danko — San Francisco, CA | OpenTable',
    summary: 'OpenTable / Resy dining reservation venue extractor via dining_reservations_html.',
    recordId: 'DINING-190',
    htmlBody: buildHtmlWithJsonLd({
      title: 'Gary Danko - San Francisco, CA | OpenTable',
      description: 'Contemporary American fine dining in San Francisco, CA.',
      url: 'https://www.opentable.com/r/gary-danko-san-francisco',
      jsonLd: {
        '@context': 'https://schema.org',
        '@type': 'Restaurant',
        name: 'Gary Danko',
        servesCuisine: 'Contemporary American',
        priceRange: '$$$$',
        telephone: '(415) 749-2060',
        acceptsReservations: 'true',
        address: {
          '@type': 'PostalAddress',
          streetAddress: '800 North Point St',
          addressLocality: 'San Francisco',
          addressRegion: 'CA',
          postalCode: '94109',
        },
        aggregateRating: { '@type': 'AggregateRating', ratingValue: 4.8, reviewCount: 3420 },
      },
      bodyHtml: `<h1>Gary Danko</h1><p>Contemporary American — San Francisco, CA</p>`,
    }),
    expectedTokens: ['Gary Danko', 'Contemporary American', 'San Francisco, CA'],
    extra: {
      domains: ['opentable.com', 'www.opentable.com', 'resy.com', 'www.resy.com'],
    },
  }),
];

export const ADAPTER_FIXTURES = Object.fromEntries(adapterFixtures.map((item) => [item.slug, item]));

export const LARGE_SITE_FIXTURES = Object.fromEntries(LARGE_SITES.map((entry) => [entry.id, entry]));

export function registerLargeSites(router, entries = LARGE_SITES) {
  for (const entry of entries) registerAdapterFixture(router, entry);
  return router;
}
