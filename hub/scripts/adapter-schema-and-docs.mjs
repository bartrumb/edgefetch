/**
 * Adapter DSL v2 Validator, AST Line/Column + Levenshtein Diagnostics,
 * Draft 2020-12 JSON Schema Generator, and Per-Adapter README Generator
 * (`hub/scripts/adapter-schema-and-docs.mjs`).
 */

import { existsSync, readdirSync, readFileSync } from 'node:fs';
import { join, posix } from 'node:path';
import { isMap, isPair, isScalar, isSeq } from 'yaml';
import { loadGoEntrySpans } from './go-entry-spans.mjs';

export const PURE_DATA_HTML_MODES = new Set([
  'dom',
  'embedded_json',
  'xml_items_table',
  'markdown_clean',
  'dsl_v2',
]);

export const VALID_USES_RE = /^(shared|engines|self|legacy)\/([a-z0-9][a-zA-Z0-9_.:-]{0,95})$/;

export const VALID_CHARSETS = [
  'alnum',
  'alnum_dash',
  'slug',
  'pkg',
  'model_slug',
  'doi_rest',
  'safe_subpath',
  'digits',
  'socrata_4x4',
  'cve_id',
  'openalex_work',
  'pmc_id',
  'nct_id',
  'npm_scope',
  'npm_pkg',
  'at_handle',
  'url_seg',
  'arxiv_id',
  'leading_digits_slug',
  'brew_id',
  'cpsc_recall_num',
  'hex',
  'cpsc_query_term',
  'notion_page_id',
  'sanity_single_doc_query',
  'prismic_single_doc_query',
  'strapi_content_type',
  'strapi_doc_id',
];

export const VALID_PARAM_TRANSFORMS = [
  'lower',
  'upper',
  'pad10_zero',
  'strip_leading_zeros',
  'leading_digits',
  'strip_dashes',
  'notion_uuid',
  'after_first_dot',
];

export const VALID_V1_FORMATS = [
  'trim',
  'strip_tags',
  'jats_abstract',
  'int_comma',
  'usd_compact',
  'usd_per_million_tokens',
  'date_parts',
  'bool_map',
  'array_len',
  'array_len_comma',
  'object_keys',
  'epoch_sec_date',
  'epoch_ms_date',
  'inverted_abstract',
  'gitlab_blob_html',
  'html_to_md',
  'se_markdown',
  'strip_leading_h1',
  'demote_h1',
  'plain_text',
  'fiscal_mmdd',
  'pubchem_toc',
  'nested_sub_values',
  'bytes_human',
];

export const VALID_COMMERCE_MODES = new Set([
  'big_cartel_json',
  'bigcommerce_sitemap',
  'ecwid_v3_json',
  'hcl_wcs_product',
  'lightspeed_ecom_json',
  'magento2_render_info',
  'medusa_product',
  'oracle_commerce_product',
  'prestashop_quickview',
  'saleor_graphql',
  'sap_occ_product',
  'sfcc_variation',
  'shopify_catalog_page',
  'shopify_product',
  'shopify_product_js',
  'spree_solidus_json',
  'squarespace_json',
  'vtex_product',
  'woocommerce_catalog_page',
  'woocommerce_product',
]);

export const VALID_JSON_MODES = new Set([
  'adp_wfn_json', 'aem_model', 'airnow_json', 'algolia_search', 'amo_addon_json', 'anaconda_json',
  'ansible_galaxy_json', 'apis_guru_json', 'arc_xp_ans', 'arcgis_hub_json',
  'artifact_hub_json', 'aur_json', 'barcodelookup_json', 'bazaarvoice_reviews', 'beehiiv_api_json',
  'bestbuy_json', 'bike_index_json', 'bikereg_json', 'biorxiv_medrxiv_json',
  'bitbucket_json', 'bloomreach_discovery', 'bls_json', 'bosch_ebike_error_code_json', 'brightcove_playback_json',
  'bts_transtats_json', 'bugzilla_json', 'bullhorn_joborder_json', 'bundlephobia_json',
  'canvas_course_json', 'carrier_tracking_json', 'cbp_cross_json', 'cdc_healthdata_json', 'census_json',
  'cert_transparency_json', 'changelog_roadmap_json', 'chronicling_america_json',
  'cisa_kev_json', 'civicclerk_json', 'cms_data_json', 'cms_mrf_json', 'college_scorecard_json',
  'congress_gov_json', 'constructor_io', 'copyright_office_json', 'core_ac_json',
  'coursedog_json', 'courtlistener_v4_json', 'coveo',
  'cve_org_json', 'dailymed_list_json', 'datacite_json', 'dblp_json', 'dealer_locator_pack', 'deps_dev_json',
  'discogs_json', 'dkan_datastore_json', 'dkan_metastore_json', 'doe_osti_json', 'dol_enforcement_json',
  'dpla_json', 'ebay_json', 'ecfr_api_json', 'eia_json', 'eightfold_board_json',
  'eightfold_job_json', 'endoflife_json', 'energy_star_json', 'epa_envirofacts_json', 'etsy_json',
  'eventbrite_json', 'everycrs_json', 'farcaster_hub_json', 'fcc_test_report_json',
  'fcc_uls_json', 'fec_json', 'fediverse_pack_json', 'fema_openfema_json',
  'ffiec_cdr_json', 'fhfa_hpi_json', 'finra_brokercheck_json', 'first_epss_json', 'flathub_json',
  'fmcsa_safer_json', 'foursquare_places_json', 'fpds_sam_awards_json', 'fueleconomy_json',
  'google_places_json', 'gov_wp_posts_json', 'grants_gov_json', 'gs1_us_json', 'gsa_site_scanning_json',
  'hathitrust_json', 'headless_cms_doc', 'healthcare_marketplace_json', 'hubspot_hubdb_json', 'hud_user_json',
  'ifixit_json', 'igdb_json', 'irs_teos_json', 'jira_public_json', 'judgeme_reviews', 'junar_tyler_json',
  'jwplayer_json', 'kaggle_json', 'khoros_message', 'klevu', 'kroger_json', 'laserfiche_doc_json',
  'laserfiche_folder_json', 'lastfm_json', 'launchpad_json', 'lemmy_json', 'libraries_io_json', 'loc_gov_json',
  'manatal_jobs_json', 'mcp_registry_json', 'medicaid_nadac_json',
  'medlineplus_connect_json', 'medium_json', 'mitre_attack_index_json', 'mitre_cwe_json', 'mlb_statsapi_json',
  'musicbrainz_json', 'nasa_ads_json', 'nasa_apis_json', 'nasdaq_data_link_json',
  'national_archives_json', 'ncaa_espn_json', 'nces_ipeds_json', 'neogov_json',
  'newsletter_ghost_json', 'nhl_api_json', 'nih_reporter_json', 'noaa_ncei_cdo_json', 'noaa_tides_json',
  'nostr_relay_json', 'notion_public_site', 'nppes_npi_json', 'nps_json',
  'nuget_registration', 'nyt_api_json', 'okendo_reviews', 'open_icecat_json', 'open_vsx_json',
  'openapi_postman_json', 'opencorporates_json', 'opendatasoft_dataset_json', 'opendatasoft_records_json',
  'opengov_json', 'openstreetmap_json', 'orcid_json', 'packagephobia_json', 'paycom_json', 'paylocity_feed',
  'podcast_index_json', 'powerreviews_reviews', 'product_hunt_json',
  'propublica_nonprofit_json', 'pubdev_json', 'rdap_bootstrap_json',
  'rdap_json', 'rebuy_searchanise_json', 'regulations_gov_json', 'repology_json', 'research_repo_pack_json',
  'reverb_listing_json', 'reverb_search_json', 'ridb_json', 'ror_json', 'rumble_odysee_json', 'runsignup_json',
  'rxnorm_json', 'sam_gov_json', 'samhsa_locator_json', 'sba_dkan_json', 'searchspring_search',
  'sec_xbrl_frames_json', 'semantic_scholar_json', 'senate_lda_json', 'setlist_fm_json',
  'shopify_filter_apps_json', 'shopify_storefront_graphql_json', 'small_search', 'smb_ats_json',
  'smithery_registry_json', 'smithsonian_open_access_json', 'snapcraft_json',
  'spotify_api_json', 'spotify_oembed_json', 'staffing_ats_json',
  'stamped_loox_junip_reviews', 'state_legislatures_json', 'state_sos_json', 'status_page_pack',
  'statuspage_v2', 'steam_store_json', 'stockist_locations', 'storemapper_locations', 'storerocket_locations',
  'strava_segments_json', 'taleo_searchjobs_json', 'threads_api_json', 'ticketmaster_json', 'tmdb_json',
  'townnews_blox_json', 'trade_gov_csl_json', 'trailforks_api_json', 'transitland_json', 'treasury_fiscal_json',
  'tumblr_api_json', 'tvmaze_json', 'twitch_kick_json', 'tyler_energov_json', 'typeform_json', 'unpaywall_json',
  'upcitemdb_json', 'usajobs_json', 'usda_fdc_json', 'usda_nass_json', 'usfs_blm_trails_json',
  'usgs_earthquakes_json', 'usgs_water_json', 'usitc_hts_json',
  'uspto_patentsview_json', 'uspto_tsdr_json', 'va_facilities_json', 'vanilla_forums', 'vendor_csaf_json',
  'vimeo_oembed_json', 'walmart_json', 'weather_gov_json', 'web_compat_json', 'wikidata_gtin_sparql_json',
  'winget_json', 'wistia_media_json', 'wordpress_plugin_json', 'wp_vip_posts_json', 'yelp_fusion_json',
  'yext_locator', 'yotpo_reviews', 'youtube_data_api_json',
]);

export const VALID_TEXT_MODES = new Set([
  'apis_guru_list_bounded', 'boarddocs_text', 'cbo_rss_xml', 'chocolatey_xml', 'cisa_advisories_rss',
  'cisa_kev_csv', 'cms_hpt_txt', 'cms_mrf_csv', 'code_by_path', 'code_or_markdown_by_path',
  'company_newsroom_rss_xml', 'dailymed_spl_xml', 'dblp_xml', 'edge_cloud_changelog_xml', 'everycrs_csv',
  'exploit_db_csv', 'exploit_db_rss', 'fed_h15_csv', 'fhfa_hpi_csv', 'fpds_atom_xml', 'frontmatter_card',
  'gao_rss_xml', 'gerrit_json', 'git_patch', 'google_shopping_feed_xml', 'html_document',
  'icimsPortal', 'ietf_rfc', 'imdb_datasets_tsv', 'javadoc_element_list_text',
  'kml_placemarks', 'medium_rss_xml', 'medium_xssi_json', 'medlineplus_xml', 'mitre_attack_stix_bundle',
  'newsletter_rss_xml', 'newswire_rss_xml', 'npr_pbs_rss_xml', 'ofac_sdn_xml', 'opengtindb_text',
  'plain_markdown', 'product_feed_discovery_xml', 'public_share_csv', 'security_txt_text', 'usgs_water_rdb',
  'ustr_301_rss_xml', 'web_compat_bounded', 'web_compat_json', 'yaml_frontmatter_card',
]);

export const VALID_UNIVERSAL_ENGINES = new Set([
  'universal_delimited_csv_tsv',
  'universal_gatsby_pagedata_twin',
  'universal_git_patch',
  'universal_hackernews_html',
  'universal_icalendar',
  'universal_inertia_page_props',
  'universal_jupyter_notebook',
  'universal_llms_txt',
  'universal_microdata_product',
  'universal_nextjs_rsc_flight',
  'universal_openapi_spec',
  'universal_pdf_text',
  'universal_platform_companion_twin',
  'universal_rss_atom_feed_xml',
  'universal_schema_org_jsonld',
  'universal_source_code',
  'universal_ssr_hydration',
  'universal_substack_preload_html',
  'universal_vcard',
  'universal_wordpress_rest_twin',
  'universal_youtube_watch_html',
  'schema-org',
  'shopify',
  'woocommerce',
  'mediawiki',
]);

export const DSL_V2_SOURCE_KINDS = new Set(['json', 'html', 'hydration', 'xml', 'delimited', 'text']);

export const DSL_V2_STEP_OPS = new Set([
  'parseJson', 'path', 'resolveUrl',
  'split', 'join', 'replaceLiteral', 'trimPrefix', 'trimSuffix', 'stripFrontmatter',
  'truncate', 'case', 'slugToTitle', 'urlSlugTitle', 'rejectNegativeTitle', 'cleanCompositeTitle',
  'trim', 'stripTags', 'stripLeadingH1', 'demoteH1', 'htmlToMd',
  'coalesce', 'lookup', 'when', 'boolMap',
  'formatDate', 'formatCurrency', 'formatNumber', 'formatBytes', 'formatDuration', 'formatUnit',
  'count', 'sum', 'max', 'min',
  'regex', 'math', 'joinNonEmpty', 'urlEncode', 'urlDecode', 'urlQuery',
  'checkDigit', 'sanitizeUntrusted', 'plainField', 'toInt', 'treeText',
]);

export const DSL_V2_RECORD_TYPES = new Set(['string', 'int', 'number', 'bool', 'array', 'objects', 'object', 'map']);
// PRIMITIVES-RFC P1 `type: objects`, `type: object` & `type: map` bounds; mirrored by dsl.ValidateRecordTypeSpec (MaxRecordObjectFields,
// MaxRecordObjectDepth, MaxRecordArrayItems, MaxRecordObjectKeyBytes, MaxRecordObjectCells, MaxRecordMapKeys,
// MaxRecordMapExcludeKeys), pinned by hub/test/adapter-dsl-record-objects.test.ts & adapter-dsl-validation-cases.test.ts.
export const DSL_V2_RECORD_OBJECT_LIMITS = {
  maxFields: 32,
  maxDepth: 2,
  maxItems: 256,
  maxKeyBytes: 64,
  maxCells: 8192,
  maxPaths: 8,
  maxSteps: 8,
  maxMapKeys: 64,
  maxMapExcludeKeys: 8,
};
// PRIMITIVES-RFC P2 bounds; mirrored by dsl.ValidateScalarStep (pinned by TestDSLV2ScalarOpsSchemaAndCompilerAgree).
export const DSL_V2_SCALAR_LIMITS = {
  regexPatternBytes: 512,
  regexToBytes: 256,
  mathArgs: 8,
  mathDecimals: 6,
  joinNonEmptyValues: 16,
  argBytes: 256,
  sepBytes: 16,
  treeTextDepth: 12,
  treeTextKeyBytes: 64,
};
export const DSL_V2_REGEX_MODES = new Set(['match', 'capture', 'replace', 'findAll']);
// PRIMITIVES-RFC P14-P16 messages; equal to the Go constants in internal/extract/dsl (ops_scalar.go,
// small_primitives.go), pinned by hub/test/adapter-dsl-small-primitives.test.ts.
export const DSL_V2_SMALL_PRIMITIVE_ERRORS = Object.freeze({
  findAllLimit: 'must be 0..4096',
  findAllMaxMatches: 'must be 0..4096',
  findAllCase: 'must be lower or upper',
  findAllOnly: 'dedupe, maxMatches and case are only valid on regex mode findAll',
  caseInsensitiveVar: 'requires paths or lenOf',
  caseInsensitiveCollection: 'requires arrayPath or arrayPaths',
  headingTemplateLen: 'must be <= 512 bytes',
  omitTruncated: 'cannot be combined with truncatedVar, omitFalseTruncated, cursorMode or totalOnly',
  urlSlugTitleValues: 'values allows at most 32 non-empty stop words of <= 64 bytes',
  urlSlugTitleMaxChars: 'maxChars must be 0..32000',
  preferWhereMatcher: 'requires either when or both path and equals',
  preferWhereWhenConflict: 'when cannot be combined with path, equals or fallbackEquals',
  preferWhereFallback: 'fallbackFirst cannot be combined with fallbackEquals or fallbackLast',
});
export const DSL_V2_URL_SLUG_STOP_WORDS = Object.freeze([
  'all', 'query', 'search', 'summary', 'reviews', 'locations', 'stores', 'entities',
  'api', 'v1', 'v2', 'v3', 'pub', 'products', 'catalog', 'indexes', 'ccstore',
  'occ', 'wcs', 'resources',
]);
// PRIMITIVES-RFC P19-P22 listing-primitive messages and bounds; equal to the Go constants in
// internal/extract/dsl/listing_primitives.go and find_array.go, pinned by hub/test/adapter-dsl-listing-primitives.test.ts.
export const DSL_V2_LISTING_PRIMITIVE_ERRORS = Object.freeze({
  conditionCaseInsensitive: 'requires field',
  limitAfterRequire: 'requires requireItemVar and columns or itemBlockTemplate, and cannot be combined with groupBy, autoColumns or recordLimit',
  pageSizeRange: 'must be 1..2000',
  pageSizeCombo: 'cannot be combined with omitTruncated or totalOnly',
  findArrayKeys: 'must list at least one key',
  findArrayTooMany: 'has more than 16 keys',
  findArrayKey: 'entries must be non-empty keys without dots',
  findArrayDepth: 'must be 0..8',
  findArraySource: 'cannot be combined with arrayPath, arrayPaths, asArray, scalarRows, objectEntries or parallelArrays',
  rowNumberVarName: 'must be a name of 1..64 letters, digits or underscores, not starting with a digit, and not index1, requireItemVar or an itemVars key',
  rowNumberVarRender: 'requires columns, itemTemplate or itemBlockTemplate, and cannot be combined with autoColumns',
  limitVarName: 'must be a var name of 1..64 letters, digits or underscores, not starting with a digit',
  limitVarCombo: 'cannot be combined with limit, textVar, treeComments or kvTable',
  listStyleValue: 'must be bullet, ordered or none',
  listStyleItemTemplate: 'requires itemTemplate',
});
export const DSL_V2_FIND_ARRAY_LIMITS = Object.freeze({ maxDepth: 8, maxKeys: 16 });
export const DSL_V2_ROW_NUMBER_VAR_MAX_LEN = 64;

/** P19 condition-leaf `caseInsensitive` rule shared with Go `dsl.ValidateConditionCaseInsensitive`. */
export function validateConditionCaseInsensitiveV2(c) {
  const hasFields = Array.isArray(c?.fields) && c.fields.length > 0;
  if (c?.caseInsensitive === true && (c.field === undefined || c.field === '') && !hasFields) {
    return `caseInsensitive ${DSL_V2_LISTING_PRIMITIVE_ERRORS.conditionCaseInsensitive}`;
  }
  return '';
}

/** P20 section `limitAfterRequire` rule shared with Go `dsl.ValidateLimitAfterRequire`. */
export function validateLimitAfterRequireV2(sec) {
  if (sec?.limitAfterRequire !== true) return '';
  const hasCols = (Array.isArray(sec.columns) && sec.columns.length > 0) || (typeof sec.itemBlockTemplate === 'string' && sec.itemBlockTemplate !== '');
  if (!sec.requireItemVar || !hasCols || sec.groupBy !== undefined || sec.autoColumns !== undefined || (sec.recordLimit ?? 0) > 0) {
    return `limitAfterRequire ${DSL_V2_LISTING_PRIMITIVE_ERRORS.limitAfterRequire}`;
  }
  return '';
}

/** Batch 22 section `rowNumberVar` rule shared with Go `dsl.ValidateRowNumberVar`. */
export function validateRowNumberVarV2(sec) {
  const name = sec?.rowNumberVar;
  if (name === undefined || name === '') return '';
  const okName = typeof name === 'string' && name.length <= DSL_V2_ROW_NUMBER_VAR_MAX_LEN && /^[A-Za-z_][A-Za-z0-9_]*$/.test(name);
  const itemVars = sec.itemVars && typeof sec.itemVars === 'object' ? sec.itemVars : {};
  if (!okName || Object.prototype.hasOwnProperty.call(itemVars, name) || name === 'index1' || name === sec.requireItemVar) {
    return `rowNumberVar ${DSL_V2_LISTING_PRIMITIVE_ERRORS.rowNumberVarName}`;
  }
  const renders = (Array.isArray(sec.columns) && sec.columns.length > 0)
    || (typeof sec.itemTemplate === 'string' && sec.itemTemplate !== '')
    || (typeof sec.itemBlockTemplate === 'string' && sec.itemBlockTemplate !== '');
  if (!renders || sec.autoColumns !== undefined) {
    return `rowNumberVar ${DSL_V2_LISTING_PRIMITIVE_ERRORS.rowNumberVarRender}`;
  }
  return '';
}

/** Batch 28 section `limitVar` rule shared with Go `dsl.ValidateLimitVar`. */
export function validateLimitVarV2(sec) {
  const name = sec?.limitVar;
  if (name === undefined || name === '') return '';
  const okName = typeof name === 'string' && name.length <= DSL_V2_ROW_NUMBER_VAR_MAX_LEN && /^[A-Za-z_][A-Za-z0-9_]*$/.test(name);
  if (!okName) {
    return `limitVar ${DSL_V2_LISTING_PRIMITIVE_ERRORS.limitVarName}`;
  }
  if ((sec.limit ?? 0) !== 0 || (typeof sec.textVar === 'string' && sec.textVar !== '') || sec.treeComments !== undefined || sec.kvTable !== undefined) {
    return `limitVar ${DSL_V2_LISTING_PRIMITIVE_ERRORS.limitVarCombo}`;
  }
  return '';
}

/** Batch 35 section `listStyle` rule shared with Go `dsl.ValidateListStyle`. */
export function validateListStyleV2(sec) {
  const ls = sec?.listStyle;
  if (ls === undefined || ls === '') return '';
  if (ls !== 'bullet' && ls !== 'ordered' && ls !== 'none') {
    return `listStyle ${DSL_V2_LISTING_PRIMITIVE_ERRORS.listStyleValue}`;
  }
  if (typeof sec.itemTemplate !== 'string' || sec.itemTemplate === '') {
    return `listStyle ${DSL_V2_LISTING_PRIMITIVE_ERRORS.listStyleItemTemplate}`;
  }
  return '';
}

/** P21 `pagination.pageSize` rule shared with Go `dsl.ValidatePageSize`. */
export function validatePageSizeV2(pg) {
  if (!pg || pg.pageSize === undefined || pg.pageSize === 0) return '';
  if (!Number.isInteger(pg.pageSize) || pg.pageSize < 0 || pg.pageSize > 2000) {
    return `pagination.pageSize ${DSL_V2_LISTING_PRIMITIVE_ERRORS.pageSizeRange}`;
  }
  if (pg.omitTruncated === true || pg.totalOnly === true) {
    return `pagination.pageSize ${DSL_V2_LISTING_PRIMITIVE_ERRORS.pageSizeCombo}`;
  }
  return '';
}

/** P22 collection `findArray` rules shared with Go `dsl.ValidateFindArray`. */
export function validateFindArrayV2(name, cp) {
  const fa = cp?.findArray;
  if (fa === undefined || fa === null) return '';
  const E = DSL_V2_LISTING_PRIMITIVE_ERRORS;
  const L = DSL_V2_FIND_ARRAY_LIMITS;
  const pfx = `collections.${name}.findArray`;
  const list = (v) => (Array.isArray(v) ? v : []);
  if (list(fa.keys).length === 0) return `${pfx}.keys ${E.findArrayKeys}`;
  if (list(fa.itemKeys).length === 0) return `${pfx}.itemKeys ${E.findArrayKeys}`;
  for (const [field, vals] of [['keys', list(fa.keys)], ['descend', list(fa.descend)], ['itemKeys', list(fa.itemKeys)]]) {
    if (vals.length > L.maxKeys) return `${pfx}.${field} ${E.findArrayTooMany}`;
    for (const k of vals) {
      if (typeof k !== 'string' || k.trim() === '' || k.includes('.')) return `${pfx}.${field} ${E.findArrayKey}`;
    }
  }
  const depth = fa.maxDepth ?? 0;
  if (!Number.isInteger(depth) || depth < 0 || depth > L.maxDepth) return `${pfx}.maxDepth ${E.findArrayDepth}`;
  const hasArrayPaths = Array.isArray(cp.arrayPaths) && cp.arrayPaths.length > 0;
  if ((typeof cp.arrayPath === 'string' && cp.arrayPath !== '') || hasArrayPaths || cp.objectEntries !== undefined
    || cp.parallelArrays !== undefined || cp.asArray === true || cp.scalarRows === true) {
    return `${pfx} ${E.findArraySource}`;
  }
  return '';
}
export const DSL_V2_REGEX_FIND_ALL_MAX = 4096;
export const DSL_V2_HEADING_TEMPLATE_MAX_BYTES = 512;
export const DSL_V2_MATH_FNS = new Set(['max', 'min', 'add', 'sub', 'mul', 'div', 'round', 'abs']);
export const DSL_V2_URL_ESCAPE_MODES = new Set(['query', 'path', 'component']);
export const DSL_V2_URL_QUERY_MODES = new Set(['get', 'set', 'delete']);
export const DSL_V2_TREE_TEXT_MODES = new Set(['editorjs']);
export const DSL_V2_PLAIN_FIELD_MODES = new Set(['escapeMarkdown', 'richMarkdown', 'textLines']);
export const DSL_V2_RESOLVE_URL_MODES = new Set(['encode']);
// PRIMITIVES-RFC P8; mirrored by dsl.ValidCheckDigitScheme (pinned by TestDSLV2CheckDigitSchemaAndCompilerAgree).
export const DSL_V2_CHECK_DIGIT_SCHEMES = new Set(['gtin', 'isbn10', 'isbn13', 'issn', 'luhn']);
export const DSL_V2_CHECK_DIGIT_NORMALIZE = new Set(['gtin14']);

export const DSL_V2_CONDITION_OPS = new Set([
  'equals', 'notEquals', 'in', 'notIn', 'contains',
  'prefix', 'notPrefix', 'suffix', 'notSuffix',
  'gt', 'gte', 'lt', 'lte', 'exists', 'truthy',
  'matches', 'lenEq', 'lenGte', 'lenLte',
  'prerelease',
]);

// PRIMITIVES-RFC P9 version ordering. Mirrors `internal/extract/dsl/version.go` (`ValidSortType`, the Max* bounds,
// `ValidateSortKeys`, `ValidatePagination`); `version_validation_cases.json` drives both validators, down to the message.
export const DSL_V2_SORT_TYPES = new Set(['str', 'num', 'date', 'bool', 'version', 'semverCore']);
export const DSL_V2_VERSION_LIMITS = Object.freeze({
  maxVersionBytes: 256,
  maxVersionSegments: 16,
  maxVersionSegmentBytes: 64,
  maxVersionTagParts: 16,
  maxSortKeys: 8,
});
export const DSL_V2_SORT_LIMITS = Object.freeze({
  maxPaths: 8,
  maxOrderValues: 32,
  maxOrderValueLen: 64,
  maxPlainChars: 32000,
});

// PRIMITIVES-RFC P9 extension (DSL v2 batch 23): `max` / `min` list aggregation. Mirrors
// `internal/extract/dsl/aggregate.go` (`AggregateTypes`, `ValidateAggregateStep`, `ValidateAggregateVar`); the
// messages are shared through `version_validation_cases.json`.
export const DSL_V2_AGGREGATE_TYPES = new Set(['str', 'num', 'date', 'version', 'semverCore']);
export const DSL_V2_AGGREGATE_ERRORS = Object.freeze({
  type: 'type must be one of str, num, date, version, semverCore',
  typeOnly: 'type is only valid on max and min',
  join: 'a var whose first step is max or min cannot set join or itemWrap',
});

// Returns "" when the step's `type` option is valid, else the message dsl.ValidateAggregateStep returns.
export function validateAggregateStepV2(st) {
  const isAgg = st?.op === 'max' || st?.op === 'min';
  const t = st?.type;
  if (!isAgg) return t !== undefined && t !== '' ? DSL_V2_AGGREGATE_ERRORS.typeOnly : '';
  if (t === undefined || t === '' || DSL_V2_AGGREGATE_TYPES.has(t)) return '';
  return DSL_V2_AGGREGATE_ERRORS.type;
}

// Returns "" unless the var's first step aggregates its list and the var also sets join or itemWrap.
export function validateAggregateVarV2(v) {
  const op = Array.isArray(v?.steps) ? v.steps[0]?.op : undefined;
  if ((op === 'max' || op === 'min') && ((v.join ?? '') !== '' || (v.itemWrap ?? '') !== '')) {
    return DSL_V2_AGGREGATE_ERRORS.join;
  }
  return '';
}

// Returns "" when the `sort` list is valid, else the message dsl.ValidateSortKeys returns.
export function validateSortKeysV2(keys) {
  if (keys === undefined) return '';
  if (!Array.isArray(keys)) return 'sort must be a list';
  if (keys.length > DSL_V2_VERSION_LIMITS.maxSortKeys) {
    return `sort has ${keys.length} keys (max ${DSL_V2_VERSION_LIMITS.maxSortKeys})`;
  }
  for (const [i, k] of keys.entries()) {
    const field = k?.field ?? '';
    const paths = Array.isArray(k?.paths) ? k.paths : [];
    const hasWhen = k?.when !== undefined && k?.when !== null;
    if (hasWhen) {
      if (field !== '' || paths.length > 0) {
        return `sort[${i}].when cannot be combined with field or paths`;
      }
      if ((k.type ?? '') !== '' || (Array.isArray(k.order) && k.order.length > 0) || (k.pattern ?? '') !== '' || (k.plainMaxChars ?? 0) !== 0) {
        return `sort[${i}].when cannot be combined with type, order, pattern or plainMaxChars`;
      }
    } else if (paths.length > 0) {
      if (field !== '') {
        return `sort[${i}]: field and paths are mutually exclusive`;
      }
      if (paths.length > DSL_V2_SORT_LIMITS.maxPaths) {
        return `sort[${i}].paths has ${paths.length} paths (max ${DSL_V2_SORT_LIMITS.maxPaths})`;
      }
      for (const [pi, p] of paths.entries()) {
        if (typeof p !== 'string' || p.trim() === '') {
          return `sort[${i}].paths[${pi}] must be a non-empty path`;
        }
      }
    } else if (typeof k?.field !== 'string' || k.field.trim() === '') {
      return `sort[${i}].field is required`;
    }
    if (k.dir !== undefined && k.dir !== '' && k.dir !== 'asc' && k.dir !== 'desc') {
      return `sort[${i}].dir ${JSON.stringify(String(k.dir))} must be asc or desc`;
    }
    if (k.type !== undefined && k.type !== '' && !DSL_V2_SORT_TYPES.has(k.type)) {
      return `sort[${i}].type ${JSON.stringify(String(k.type))} must be one of str, num, date, bool, version, semverCore`;
    }
    if (k.order !== undefined) {
      if (!Array.isArray(k.order)) return `sort[${i}].order must be a list`;
      if (k.order.length > 0) {
        if ((k.type ?? '') !== '' && k.type !== 'str') {
          return `sort[${i}].order is only valid on str sort keys`;
        }
        if (k.order.length > DSL_V2_SORT_LIMITS.maxOrderValues) {
          return `sort[${i}].order has ${k.order.length} values (max ${DSL_V2_SORT_LIMITS.maxOrderValues})`;
        }
        for (const [oi, ov] of k.order.entries()) {
          if (typeof ov !== 'string' || ov.trim() === '' || Buffer.byteLength(ov, 'utf8') > DSL_V2_SORT_LIMITS.maxOrderValueLen) {
            return `sort[${i}].order[${oi}] must be 1..${DSL_V2_SORT_LIMITS.maxOrderValueLen} non-space chars`;
          }
        }
      }
    }
    if (k.pattern !== undefined && k.pattern !== '') {
      if ((k.type ?? '') !== '' && k.type !== 'str' && k.type !== 'version' && k.type !== 'semverCore') {
        return `sort[${i}].pattern is only valid on str, version or semverCore sort keys`;
      }
      if (typeof k.pattern !== 'string' || k.pattern.trim() === '') {
        return `sort[${i}].pattern must be non-blank`;
      }
      if (Buffer.byteLength(k.pattern, 'utf8') > DSL_V2_CONDITION_MAX_REGEX_BYTES) {
        return `sort[${i}].pattern exceeds ${DSL_V2_CONDITION_MAX_REGEX_BYTES} bytes`;
      }
    }
    if (k.plainMaxChars !== undefined && k.plainMaxChars !== 0) {
      if ((k.type ?? '') !== '' && k.type !== 'str' && k.type !== 'version' && k.type !== 'semverCore') {
        return `sort[${i}].plainMaxChars is only valid on str, version or semverCore sort keys`;
      }
      if (!Number.isInteger(k.plainMaxChars) || k.plainMaxChars < 1 || k.plainMaxChars > DSL_V2_SORT_LIMITS.maxPlainChars) {
        return `sort[${i}].plainMaxChars must be 1..${DSL_V2_SORT_LIMITS.maxPlainChars}`;
      }
    }
  }
  return '';
}

// Returns "" when `pagination.totalOnly` is unused or valid, else the message dsl.ValidatePagination returns.
export function validatePaginationV2(pg) {
  if (!pg) return '';
  if (pg.truncatedVar !== undefined && (typeof pg.truncatedVar !== 'string' || pg.truncatedVar.length === 0 || pg.truncatedVar.length > 64)) {
    return 'pagination.truncatedVar must be a var name of 1..64 chars';
  }
  if (pg.nextCursorVar !== undefined && (typeof pg.nextCursorVar !== 'string' || pg.nextCursorVar.length === 0 || pg.nextCursorVar.length > 64)) {
    return 'pagination.nextCursorVar must be a var name of 1..64 chars';
  }
  if (pg.nextCursorVar !== undefined && pg.nextCursorVar !== '' && pg.nextCursorPath !== undefined && pg.nextCursorPath !== '') {
    return 'pagination: nextCursorVar and nextCursorPath are mutually exclusive';
  }
  if (pg.omitTruncated === true && ((pg.truncatedVar !== undefined && pg.truncatedVar !== '') || pg.omitFalseTruncated === true
    || (pg.cursorMode !== undefined && pg.cursorMode !== '') || pg.totalOnly === true)) {
    return `pagination.omitTruncated ${DSL_V2_SMALL_PRIMITIVE_ERRORS.omitTruncated}`;
  }
  const pageSizeErr = validatePageSizeV2(pg);
  if (pageSizeErr) return pageSizeErr;
  if (pg.pageInfo !== undefined && pg.pageInfo !== null) {
    if (typeof pg.pageInfo !== 'object' || Array.isArray(pg.pageInfo)) {
      return 'pagination.pageInfo must be an object';
    }
    if (pg.totalOnly === true || pg.omitTruncated === true) {
      return 'pagination.pageInfo cannot be combined with totalOnly or omitTruncated';
    }
    const pi = pg.pageInfo;
    const isIdent = (s) => typeof s === 'string' && s.length >= 1 && s.length <= 64 && /^[A-Za-z_][A-Za-z0-9_]*$/.test(s);
    if (pi.pageVar !== undefined && pi.pageVar !== '' && !isIdent(pi.pageVar)) {
      return 'pagination.pageInfo.pageVar must be a var name of 1..64 chars';
    }
    if (pi.limitVar !== undefined && pi.limitVar !== '' && !isIdent(pi.limitVar)) {
      return 'pagination.pageInfo.limitVar must be a var name of 1..64 chars';
    }
    if (pi.nextUrlVar !== undefined && pi.nextUrlVar !== '' && !isIdent(pi.nextUrlVar)) {
      return 'pagination.pageInfo.nextUrlVar must be a var name of 1..64 chars';
    }
    if (pi.limit !== undefined && (!Number.isInteger(pi.limit) || pi.limit < 0 || pi.limit > 2000)) {
      return 'pagination.pageInfo.limit must be 0..2000';
    }
    if ((pi.limit ?? 0) > 0 && pi.limitVar !== undefined && pi.limitVar !== '') {
      return 'pagination.pageInfo: limit and limitVar are mutually exclusive';
    }
    if (pi.onlyWhenTruncated !== undefined && typeof pi.onlyWhenTruncated !== 'boolean') {
      return 'pagination.pageInfo.onlyWhenTruncated must be a boolean';
    }
  }
  if (pg.onlyWhenTruncated !== undefined && typeof pg.onlyWhenTruncated !== 'boolean') {
    return 'pagination.onlyWhenTruncated must be a boolean';
  }
  if (pg.onlyWhenTruncated === true && (pg.totalOnly === true || pg.omitTruncated === true || pg.omitFalseTruncated === true)) {
    return 'pagination.onlyWhenTruncated cannot be combined with totalOnly, omitTruncated or omitFalseTruncated';
  }
  if (pg.totalOnly !== true) return '';
  const set = (v) => v !== undefined && v !== '' && v !== false;
  if (!set(pg.totalPath) && !set(pg.totalVar) && pg.totalFromCollection !== true && pg.defaultTotal === undefined) {
    return 'pagination.totalOnly requires totalPath, totalVar, totalFromCollection or defaultTotal';
  }
  if (set(pg.returnedVar) || pg.omitFalseTruncated === true || set(pg.cursorMode) || set(pg.idField)) {
    return 'pagination.totalOnly cannot be combined with returnedVar, omitFalseTruncated, cursorMode or idField';
  }
  return '';
}

// P6 collection-source bounds (PRIMITIVES-RFC). Mirrors `internal/extract/dsl/types.go`
// (`MaxCollectionArrayPaths`, `MaxUnnestStages`, `MaxUnnestParentFields`, `MaxConcatSources`, `MaxEmptyRecordFields`);
// `TestDSLV2CollectionSourcesSchemaAndCompilerAgree` keeps the two in sync.
export const DSL_V2_COLLECTION_LIMITS = Object.freeze({
  maxArrayPaths: 8,
  maxUnnestStages: 2,
  maxUnnestParentFields: 16,
  maxConcatSources: 8,
  maxEmptyRecordFields: 32,
});

const dslV2FirstPathSegment = (p) => {
  const t = String(p ?? '').trim();
  const i = t.search(/[.[]/);
  return i >= 0 ? t.slice(0, i) : t;
};

const dslV2CollectionSourcePaths = (cp) => {
  const paths = Array.isArray(cp?.arrayPaths) ? cp.arrayPaths : [];
  return typeof cp?.arrayPath === 'string' && cp.arrayPath !== '' ? [cp.arrayPath, ...paths] : paths;
};

/** Other collections that `name` reads through `concat` or an `arrayPath(s)` first segment (sorted). Mirrors Go `CollectionDependencies`. */
export function dslV2CollectionDependencies(name, cols) {
  const cp = cols?.[name];
  if (!cp || typeof cp !== 'object') return [];
  const deps = new Set();
  const add = (d) => {
    if (d && d !== name && Object.prototype.hasOwnProperty.call(cols, d)) deps.add(d);
  };
  for (const c of Array.isArray(cp.concat) ? cp.concat : []) add(c);
  for (const p of dslV2CollectionSourcePaths(cp)) add(dslV2FirstPathSegment(p));
  if (typeof cp.pinFirst?.fromCollection === 'string' && cp.pinFirst.fromCollection !== '') {
    add(cp.pinFirst.fromCollection);
  }
  if (typeof cp.join?.fromCollection === 'string' && cp.join.fromCollection !== '') {
    add(cp.join.fromCollection);
  }
  if (typeof cp.tupleRows?.columnsPath === 'string' && cp.tupleRows.columnsPath !== '') {
    add(dslV2FirstPathSegment(cp.tupleRows.columnsPath));
  }
  for (const rp of Array.isArray(cp.treeWalk?.rootPaths) ? cp.treeWalk.rootPaths : []) {
    add(dslV2FirstPathSegment(rp));
  }
  return [...deps].sort();
}

/**
 * P6 collection checks shared with Go `dsl.ValidateCollections`: one source kind, bounded `arrayPaths`,
 * `asArray` needs a path, `unnest` stage/parentFields bounds, `concat` names declared collections, no cycles.
 * Returns '' when valid, else a message relative to the spec.
 */
// PRIMITIVES-RFC P24 `objectEntries.valueField` (scalar entries become rows). Mirrors Go `dsl.ValidateObjectEntries`;
// the shared case table is internal/extract/dsl/testdata/object_entries_validation_cases.json.
export const DSL_V2_OBJECT_ENTRIES_VALUE_FIELD_MAX = 64;

/** '' when `oe` (an `objectEntries` source) is valid or unused. */
export function validateObjectEntriesV2(oe) {
  if (!oe || typeof oe !== 'object') return '';
  const vf = oe.valueField ?? '';
  if (vf === '') return '';
  if (typeof vf !== 'string') return 'objectEntries.valueField must be a string';
  if (vf.trim() !== vf) return 'objectEntries.valueField must not have leading or trailing spaces';
  if (vf.length > DSL_V2_OBJECT_ENTRIES_VALUE_FIELD_MAX) {
    return `objectEntries.valueField must be <= ${DSL_V2_OBJECT_ENTRIES_VALUE_FIELD_MAX} chars`;
  }
  const keyField = oe.keyField || 'key';
  if (vf === keyField) return 'objectEntries.valueField must differ from keyField';
  return '';
}

export function validateCollectionsV2(cols) {
  if (!cols || typeof cols !== 'object') return '';
  const L = DSL_V2_COLLECTION_LIMITS;
  const names = Object.keys(cols).sort();
  for (const name of names) {
    const cp = cols[name] ?? {};
    const arrayPaths = Array.isArray(cp.arrayPaths) ? cp.arrayPaths : [];
    const hasPath = (typeof cp.arrayPath === 'string' && cp.arrayPath !== '') || arrayPaths.length > 0;
    const oeErr = validateObjectEntriesV2(cp.objectEntries);
    if (oeErr) return `collections.${name}.${oeErr}`;
    const findArrayErr = validateFindArrayV2(name, cp);
    if (findArrayErr) return findArrayErr;
    const hasFindArray = cp.findArray !== undefined && cp.findArray !== null;
    const treeWalkErr = validateTreeWalkV2(name, cp);
    if (treeWalkErr) return treeWalkErr;
    const hasTreeWalk = cp.treeWalk !== undefined && cp.treeWalk !== null;
    const sources = (hasPath ? 1 : 0) + (cp.objectEntries !== undefined ? 1 : 0) + (cp.parallelArrays !== undefined ? 1 : 0)
      + (hasFindArray ? 1 : 0) + (hasTreeWalk ? 1 : 0);
    const concat = Array.isArray(cp.concat) ? cp.concat : [];
    const unnest = Array.isArray(cp.unnest) ? cp.unnest : [];
    if (sources > 1) return `collections.${name}: use only one of arrayPath/arrayPaths, objectEntries or parallelArrays`;
    if (cp.arrayPath && arrayPaths.length > 0) return `collections.${name}: arrayPath and arrayPaths are mutually exclusive`;
    if (arrayPaths.length > L.maxArrayPaths) return `collections.${name}.arrayPaths has ${arrayPaths.length} paths (max ${L.maxArrayPaths})`;
    for (const [i, p] of arrayPaths.entries()) {
      if (typeof p !== 'string' || p.trim() === '') return `collections.${name}.arrayPaths[${i}] must be a non-empty path`;
    }
    if (cp.asArray === true && !hasPath) return `collections.${name}.asArray requires arrayPath or arrayPaths`;
    if (cp.scalarRows === true && !hasPath) return `collections.${name}.scalarRows requires arrayPath or arrayPaths`;
    if (cp.splitSep !== undefined && cp.splitSep !== '') {
      if (typeof cp.splitSep !== 'string') return `collections.${name}.splitSep must be a string`;
      if (cp.scalarRows !== true) return `collections.${name}.splitSep requires scalarRows`;
      if (Buffer.byteLength(cp.splitSep, 'utf8') > 16) return `collections.${name}.splitSep must be <= 16 bytes`;
    }
    if (cp.tupleRows !== undefined && cp.tupleRows !== null) {
      const tupleErr = validateTupleRowsV2(name, cp, hasPath);
      if (tupleErr) return tupleErr;
    }
    if (cp.caseInsensitive === true && !hasPath && !hasFindArray) {
      return `collections.${name}.caseInsensitive ${DSL_V2_SMALL_PRIMITIVE_ERRORS.caseInsensitiveCollection}`;
    }
    const sortErr = validateSortKeysV2(cp.sort);
    if (sortErr) return `collections.${name}.${sortErr}`;
    if (sources === 0 && concat.length === 0) {
      return `collections.${name} needs a source (arrayPath, arrayPaths, findArray, objectEntries, parallelArrays) or concat`;
    }
    if (unnest.length > L.maxUnnestStages) return `collections.${name}.unnest has ${unnest.length} stages (max ${L.maxUnnestStages})`;
    if (unnest.length > 0 && sources === 0) return `collections.${name}.unnest requires a source`;
    for (const [i, st] of unnest.entries()) {
      if (typeof st?.childPath !== 'string' || st.childPath.trim() === '') return `collections.${name}.unnest[${i}].childPath is required`;
      if (st.keepParent !== undefined && typeof st.keepParent !== 'boolean') return `collections.${name}.unnest[${i}].keepParent must be a boolean`;
      if (st.includeParent !== undefined && typeof st.includeParent !== 'boolean') return `collections.${name}.unnest[${i}].includeParent must be a boolean`;
      if (st.scalarRows !== undefined && typeof st.scalarRows !== 'boolean') return `collections.${name}.unnest[${i}].scalarRows must be a boolean`;
      if (st.keepParent === true && st.includeParent === true) {
        return `collections.${name}.unnest[${i}]: keepParent and includeParent are mutually exclusive`;
      }
      const pf = st.parentFields && typeof st.parentFields === 'object' ? st.parentFields : {};
      const pfKeys = Object.keys(pf).sort();
      if (pfKeys.length > L.maxUnnestParentFields) {
        return `collections.${name}.unnest[${i}].parentFields has ${pfKeys.length} keys (max ${L.maxUnnestParentFields})`;
      }
      for (const k of pfKeys) {
        if (k.trim() === '' || typeof pf[k] !== 'string' || pf[k].trim() === '') {
          return `collections.${name}.unnest[${i}].parentFields needs non-empty keys and paths`;
        }
        if (k === (st.keyField ?? '')) return `collections.${name}.unnest[${i}].parentFields.${k} collides with keyField`;
      }
    }
    if (concat.length > L.maxConcatSources) return `collections.${name}.concat has ${concat.length} entries (max ${L.maxConcatSources})`;
    for (const [i, c] of concat.entries()) {
      if (c === name) return `collections.${name}.concat[${i}] cannot reference itself`;
      if (!Object.prototype.hasOwnProperty.call(cols, c)) return `collections.${name}.concat[${i}] ${JSON.stringify(c)} is not a declared collection`;
    }
    if (cp.reverse !== undefined && typeof cp.reverse !== 'boolean') {
      return `collections.${name}.reverse must be a boolean`;
    }
    if (cp.keepLast !== undefined && typeof cp.keepLast !== 'boolean') {
      return `collections.${name}.keepLast must be a boolean`;
    }
    if (cp.keepLast === true && (cp.limit ?? 0) <= 0) {
      return `collections.${name}.keepLast requires limit > 0`;
    }
    const joinErr = validateCollectionJoinV2(name, cp.join, cols);
    if (joinErr) return joinErr;
    if (cp.pinFirst !== undefined && cp.pinFirst !== null) {
      if (typeof cp.pinFirst !== 'object' || Array.isArray(cp.pinFirst)) {
        return `collections.${name}.pinFirst must be an object`;
      }
      const hasWhen = cp.pinFirst.when !== undefined && cp.pinFirst.when !== null;
      const fromCol = cp.pinFirst.fromCollection ?? '';
      const keyFld = cp.pinFirst.keyField ?? '';
      const hasFrom = fromCol !== '' || keyFld !== '';
      if (hasWhen === hasFrom) {
        return `collections.${name}.pinFirst requires either when or fromCollection+keyField`;
      }
      if (hasFrom) {
        if (typeof fromCol !== 'string' || fromCol.trim() === '' || typeof keyFld !== 'string' || keyFld.trim() === '') {
          return `collections.${name}.pinFirst requires both fromCollection and keyField`;
        }
        if (fromCol === name) {
          return `collections.${name}.pinFirst.fromCollection cannot reference itself`;
        }
        if (!Object.prototype.hasOwnProperty.call(cols, fromCol)) {
          return `collections.${name}.pinFirst.fromCollection ${JSON.stringify(fromCol)} is not a declared collection`;
        }
      }
    }
  }
  // Deterministic cycle search (sorted start, sorted deps); mirrors Go `findCollectionCycle`.
  const state = new Map();
  const stack = [];
  let cycle = null;
  const visit = (n) => {
    state.set(n, 1);
    stack.push(n);
    for (const d of dslV2CollectionDependencies(n, cols)) {
      const st = state.get(d) ?? 0;
      if (st === 1) {
        cycle = [...stack.slice(stack.indexOf(d)), d];
        return true;
      }
      if (st === 0 && visit(d)) return true;
    }
    stack.pop();
    state.set(n, 2);
    return false;
  };
  for (const n of names) {
    if ((state.get(n) ?? 0) === 0 && visit(n)) return `collections form a cycle: ${cycle.join(' -> ')}`;
  }
  return '';
}

function validateTupleRowsV2(name, cp, hasPath) {
  const tr = cp.tupleRows;
  const base = `collections.${name}.tupleRows`;
  if (typeof tr !== 'object' || Array.isArray(tr)) return `${base} must be an object`;
  if (!hasPath) return `${base} requires arrayPath or arrayPaths`;
  if (cp.asArray === true || cp.scalarRows === true) return `${base} cannot be combined with asArray or scalarRows`;
  if (tr.headerFromFirstRow !== undefined && typeof tr.headerFromFirstRow !== 'boolean') {
    return `${base}.headerFromFirstRow must be a boolean`;
  }
  const colsPath = tr.columnsPath ?? '';
  const tupleField = tr.tupleField ?? '';
  const intoField = tr.intoField ?? '';
  if (tr.headerFromFirstRow === true && (colsPath !== '' || tupleField !== '')) {
    return `${base}.headerFromFirstRow cannot be combined with columnsPath or tupleField`;
  }
  if (tupleField !== '' && (typeof colsPath !== 'string' || colsPath.trim() === '')) {
    return `${base}.tupleField requires columnsPath`;
  }
  if (typeof colsPath !== 'string' || colsPath.length > 256) return `${base}.columnsPath must be <= 256 chars`;
  if (typeof tupleField !== 'string' || tupleField.length > 256 || tupleField.includes('[*]')) {
    return `${base}.tupleField must be a plain path <= 256 chars`;
  }
  if (intoField !== '') {
    if (tupleField === '') return `${base}.intoField requires tupleField`;
    if (typeof intoField !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]*$/.test(intoField) || intoField.length > 64) {
      return `${base}.intoField must be an identifier of at most 64 chars`;
    }
  }
  const defFirst = tr.defaultFirstHeader ?? '';
  const defFallback = tr.defaultHeaderFallback ?? '';
  const emptyFallback = tr.emptyHeaderFallback ?? '';
  if ((defFirst !== '' || defFallback !== '') && (colsPath === '' || tupleField !== '')) {
    return `${base}.defaultFirstHeader and defaultHeaderFallback require columnsPath without tupleField`;
  }
  if (typeof emptyFallback !== 'string' || typeof defFirst !== 'string' || typeof defFallback !== 'string'
    || emptyFallback.length > 64 || defFirst.length > 64 || defFallback.length > 64) {
    return `${base} header fallback strings must be <= 64 chars`;
  }
  const AC = DSL_V2_AUTO_COLUMNS_LIMITS;
  if (!dslV2IntIn(tr.maxCols ?? 0, 0, AC.maxCols)) return `${base}.maxCols (${tr.maxCols}) out of range 0..${AC.maxCols}`;
  if (!dslV2IntIn(tr.headerMaxChars ?? 0, 0, AC.maxChars)) {
    return `${base}.headerMaxChars (${tr.headerMaxChars}) out of range 0..${AC.maxChars}`;
  }
  if (!dslV2IntIn(tr.minLength ?? 0, 0, AC.maxCols)) return `${base}.minLength (${tr.minLength}) out of range 0..${AC.maxCols}`;
  return '';
}

/** P6 section `emptyRecordFields` checks shared with Go `dsl.ValidateSectionEmptyRecord` ('' when valid or unused). */
export function validateSectionEmptyRecordV2(sec) {
  const fields = sec?.emptyRecordFields;
  if (!fields || typeof fields !== 'object' || Object.keys(fields).length === 0) return '';
  const n = Object.keys(fields).length;
  if (n > DSL_V2_COLLECTION_LIMITS.maxEmptyRecordFields) {
    return `emptyRecordFields has ${n} keys (max ${DSL_V2_COLLECTION_LIMITS.maxEmptyRecordFields})`;
  }
  if (sec.failIfEmptyRows === true) return 'emptyRecordFields and failIfEmptyRows are mutually exclusive';
  if (sec.subsectionsArrayPath) return 'emptyRecordFields is not supported on subsectionsArrayPath sections';
  if (!sec.arrayPath && !sec.listArrayPath && !sec.singleObjectPath && sec.objectEntries === undefined && sec.parallelArrays === undefined) {
    return 'emptyRecordFields requires a collection-backed section (arrayPath, listArrayPath, singleObjectPath, objectEntries or parallelArrays)';
  }
  for (const k of Object.keys(fields).sort()) {
    if (k.trim() === '') return 'emptyRecordFields keys must be non-empty';
  }
  return '';
}

/** P11 section `recordLimit` checks shared with Go `dsl.ValidateSectionRecordLimit` ('' when valid or unused). */
export function validateSectionRecordLimitV2(sec) {
  const n = sec?.recordLimit;
  if (n === undefined || n === 0) return '';
  if (!Number.isInteger(n) || n < 0 || n > DSL_V2_LINE_READER_LIMITS.maxSectionRecordLimit) {
    return `recordLimit (${n}) out of range 0..${DSL_V2_LINE_READER_LIMITS.maxSectionRecordLimit}`;
  }
  const hasRecords = (sec.recordFields && Object.keys(sec.recordFields).length > 0) || (sec.recordTypes && Object.keys(sec.recordTypes).length > 0);
  const columnsRecords = Array.isArray(sec.columns) && sec.columns.length > 0 && hasRecords;
  // DSL v2 batch 18: a P7 autoColumns table that emits `records` takes the same cap.
  const autoColumnsRecords = sec.autoColumns !== undefined && sec.autoColumns !== null &&
    sec.autoColumns.records !== undefined && sec.autoColumns.records !== null;
  if (!columnsRecords && !autoColumnsRecords) {
    return 'recordLimit requires columns with recordFields or recordTypes, or autoColumns with records';
  }
  return '';
}

// P7 `autoColumns` bounds (PRIMITIVES-RFC). Mirrors `internal/extract/dsl/auto_columns.go` (`MaxAutoColumns`,
// `MaxAutoColumnsFirstN`, `MaxAutoColumnsListEntries`, `MaxAutoColumnsChars`, `MaxAutoColumnsRecordFields`);
// hub/test/adapter-dsl-auto-columns.test.ts keeps the two in sync.
export const DSL_V2_AUTO_COLUMNS_LIMITS = Object.freeze({
  maxCols: 32,
  maxFirstN: 50,
  maxListEntries: 16,
  maxChars: 1000,
  maxRecordFields: 32,
});
export const DSL_V2_AUTO_COLUMNS_FROM = new Set(['firstRowKeys', 'unionKeysFirstN', 'labels', 'headerRow']);
// P23 `autoColumns.headerFallback` cap (Go `MaxAutoColumnsHeaderFallback`).
export const DSL_V2_AUTO_COLUMNS_HEADER_FALLBACK_MAX = 64;

const dslV2IntIn = (v, lo, hi) => v === undefined || (Number.isInteger(v) && v >= lo && v <= hi);

// `source.json.htmlFragments` bounds (HTML selection over a JSON string field). Mirrors
// `internal/extract/dsl/html_fragments.go` (`MaxHTMLFragments`, `MaxHTMLFragmentBytes`, `MaxHTMLFragmentOutputs`,
// `MaxHTMLFragmentNameLen`, `MaxHTMLFragmentPathLen`) and the HTML source's `selectAll` / `tables` caps;
// hub/test/adapter-dsl-html-fragments.test.ts keeps the two in sync.
export const DSL_V2_HTML_FRAGMENT_LIMITS = Object.freeze({
  maxFragments: 4,
  maxBytes: 2 * 1024 * 1024,
  maxOutputs: 16,
  maxNameLen: 64,
  maxPathLen: 256,
  maxSelectAllItems: 500,
  maxTableRows: 500,
  maxTableCols: 32,
});

const dslV2SortedKeys = (o) => (o && typeof o === 'object' && !Array.isArray(o) ? Object.keys(o).sort() : []);

/**
 * `source.json.htmlFragments` checks shared with Go `dsl.ValidateHTMLFragments` ('' when valid or unused). Messages
 * are relative to the spec (`source.json.htmlFragments[0].path is required`); both validators run
 * internal/extract/dsl/testdata/html_fragments_validation_cases.json.
 */
export function validateJsonHtmlFragmentsV2(frags) {
  if (frags === undefined || frags === null) return '';
  const L = DSL_V2_HTML_FRAGMENT_LIMITS;
  const base = 'source.json.htmlFragments';
  if (!Array.isArray(frags)) return `${base} must be a list`;
  if (frags.length > L.maxFragments) return `${base}: at most ${L.maxFragments} fragments`;
  const seen = new Set();
  for (let i = 0; i < frags.length; i++) {
    const fr = frags[i] ?? {};
    const ctx = `${base}[${i}]`;
    const path = typeof fr.path === 'string' ? fr.path : '';
    if (path.trim() === '') return `${ctx}.path is required`;
    if (Buffer.byteLength(path, 'utf8') > L.maxPathLen) return `${ctx}.path must be <= ${L.maxPathLen} chars`;
    if (path.includes('[*]')) return `${ctx}.path must not fan out ([*])`;
    if (!dslV2IntIn(fr.maxBytes, 0, L.maxBytes)) return `${ctx}.maxBytes must be 0..${L.maxBytes}`;
    const sel = dslV2SortedKeys(fr.selectAll);
    const tbl = dslV2SortedKeys(fr.tables);
    const dl = dslV2SortedKeys(fr.dlKv);
    const outputs = sel.length + tbl.length + dl.length;
    if (outputs === 0) return `${ctx} must define selectAll, tables or dlKv`;
    if (outputs > L.maxOutputs) return `${ctx}: at most ${L.maxOutputs} outputs`;
    const checkName = (kind, name) => {
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name) || name.length > L.maxNameLen) {
        return `${ctx}.${kind}.${name}: output name must be an identifier of at most ${L.maxNameLen} chars`;
      }
      if (seen.has(name)) return `${ctx}.${kind}.${name}: duplicate output name`;
      seen.add(name);
      return '';
    };
    for (const name of sel) {
      const msg = checkName('selectAll', name);
      if (msg) return msg;
      const sa = fr.selectAll[name] ?? {};
      if (typeof sa.css !== 'string' || sa.css.trim() === '') return `${ctx}.selectAll.${name}.css is required`;
      if (!dslV2IntIn(sa.maxItems, 0, L.maxSelectAllItems)) return `${ctx}.selectAll.${name}.maxItems must be 0..${L.maxSelectAllItems}`;
      const structErr = validateSelectAllStructuredFieldsV2(sa);
      if (structErr) return `${ctx}.selectAll.${name}.${structErr}`;
      const exclErr = validateSelectAllExcludeCssV2(sa);
      if (exclErr) return `${ctx}.selectAll.${name}.${exclErr}`;
    }
    for (const name of tbl) {
      const msg = checkName('tables', name);
      if (msg) return msg;
      const tb = fr.tables[name] ?? {};
      if (tb.mode !== undefined && tb.mode !== '' && tb.mode !== 'rows' && tb.mode !== 'kv') {
        return `${ctx}.tables.${name}.mode must be rows or kv`;
      }
      if (!dslV2IntIn(tb.maxRows, 0, L.maxTableRows)) return `${ctx}.tables.${name}.maxRows must be 0..${L.maxTableRows}`;
      if (!dslV2IntIn(tb.maxCols, 0, L.maxTableCols)) return `${ctx}.tables.${name}.maxCols must be 0..${L.maxTableCols}`;
      const tblExtErr = validateHtmlTableExtV2(tb);
      if (tblExtErr) return `${ctx}.tables.${name}.${tblExtErr}`;
    }
    for (const name of dl) {
      const msg = checkName('dlKv', name);
      if (msg) return msg;
    }
  }
  return '';
}

export const DSL_V2_RESOLVE_REFS_LIMITS = Object.freeze({
  maxRefs: 4,
  maxPaths: 6,
  maxKeys: 4,
  maxNameLen: 64,
  maxPathLen: 256,
});

/** `source.json.resolveRefs` checks shared with Go `dsl.ValidateResolveRefs` ('' when valid or unused). */
export function validateJsonResolveRefsV2(refs) {
  if (refs === undefined || refs === null) return '';
  const L = DSL_V2_RESOLVE_REFS_LIMITS;
  const base = 'source.json.resolveRefs';
  if (!Array.isArray(refs)) return `${base} must be a list`;
  if (refs.length > L.maxRefs) return `${base}: at most ${L.maxRefs} entries`;
  const checkPlainPath = (ctx, p, maxLen) => {
    if (typeof p !== 'string' || p.trim() === '' || Buffer.byteLength(p, 'utf8') > maxLen) {
      return `${ctx} must be 1..${maxLen} chars`;
    }
    if (p.includes('[*]')) return `${ctx} must not fan out ([*])`;
    return '';
  };
  for (let i = 0; i < refs.length; i++) {
    const r = refs[i] ?? {};
    const ctx = `${base}[${i}]`;
    if (r.scopePaths !== undefined && !Array.isArray(r.scopePaths)) return `${ctx}.scopePaths must be a list`;
    const spList = Array.isArray(r.scopePaths) ? r.scopePaths : [];
    if (spList.length > L.maxPaths) return `${ctx}.scopePaths: at most ${L.maxPaths} paths`;
    for (let si = 0; si < spList.length; si++) {
      const msg = checkPlainPath(`${ctx}.scopePaths[${si}]`, spList[si], L.maxPathLen);
      if (msg) return msg;
    }
    const hasPoolPath = r.poolPath !== undefined && r.poolPath !== '';
    const hasPoolField = r.poolField !== undefined && r.poolField !== '';
    if (hasPoolPath === hasPoolField) return `${ctx}: set exactly one of poolPath or poolField`;
    if (hasPoolPath) {
      const msg = checkPlainPath(`${ctx}.poolPath`, r.poolPath, L.maxPathLen);
      if (msg) return msg;
    } else {
      const msg = checkPlainPath(`${ctx}.poolField`, r.poolField, L.maxPathLen);
      if (msg) return msg;
    }
    const pkList = Array.isArray(r.poolKeyFields) ? r.poolKeyFields : [];
    const hasPoolKeys = pkList.length > 0;
    const hasPoolArrKey = r.poolArrayKeyField !== undefined && r.poolArrayKeyField !== '';
    if (hasPoolKeys === hasPoolArrKey) return `${ctx}: set either poolKeyFields or poolArrayKeyField`;
    const rkList = Array.isArray(r.refKeyFields) ? r.refKeyFields : [];
    if (hasPoolKeys) {
      if (pkList.length > L.maxKeys) return `${ctx}.poolKeyFields: at most ${L.maxKeys} keys`;
      for (let ki = 0; ki < pkList.length; ki++) {
        const msg = checkPlainPath(`${ctx}.poolKeyFields[${ki}]`, pkList[ki], 128);
        if (msg) return msg;
      }
      if (rkList.length !== pkList.length) return `${ctx}.refKeyFields must have the same length as poolKeyFields`;
    } else {
      const msg = checkPlainPath(`${ctx}.poolArrayKeyField`, r.poolArrayKeyField, 128);
      if (msg) return msg;
      if (rkList.length !== 1) return `${ctx}.refKeyFields must have 1 entry when poolArrayKeyField is set`;
    }
    for (let ri = 0; ri < rkList.length; ri++) {
      const msg = checkPlainPath(`${ctx}.refKeyFields[${ri}]`, rkList[ri], 128);
      if (msg) return msg;
    }
    const tfList = Array.isArray(r.targetFields) ? r.targetFields : [];
    if (tfList.length === 0 || tfList.length > L.maxPaths) return `${ctx}.targetFields: needs 1..${L.maxPaths} paths`;
    for (let ti = 0; ti < tfList.length; ti++) {
      const msg = checkPlainPath(`${ctx}.targetFields[${ti}]`, tfList[ti], L.maxPathLen);
      if (msg) return msg;
    }
    const hasInto = r.intoField !== undefined && r.intoField !== '';
    const hasTargetInto = r.targetIntoField !== undefined && r.targetIntoField !== '';
    if (hasInto === hasTargetInto) return `${ctx}: set exactly one of intoField or targetIntoField`;
    const fieldName = hasTargetInto ? r.targetIntoField : r.intoField;
    const fieldCtx = hasTargetInto ? `${ctx}.targetIntoField` : `${ctx}.intoField`;
    if (typeof fieldName !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]*$/.test(fieldName) || fieldName.length > L.maxNameLen) {
      return `${fieldCtx}: must be an identifier of at most ${L.maxNameLen} chars`;
    }
    if (r.ignoreCase !== undefined && typeof r.ignoreCase !== 'boolean') {
      return `${ctx}.ignoreCase must be a boolean`;
    }
  }
  return '';
}

export const DSL_V2_TREE_WALK_LIMITS = Object.freeze({
  maxDepth: 24,
  maxNodes: 2000,
  maxRootPaths: 8,
  maxSkipKeys: 16,
  maxSkipPrefixes: 8,
});

/** `collections.<name>.treeWalk` checks shared with Go `dsl.ValidateTreeWalk`. */
export function validateTreeWalkV2(name, cp) {
  const tw = cp?.treeWalk;
  if (tw === undefined || tw === null) return '';
  const L = DSL_V2_TREE_WALK_LIMITS;
  const base = `collections.${name}.treeWalk`;
  if (typeof tw !== 'object' || Array.isArray(tw)) return `${base} must be an object`;
  const rps = Array.isArray(tw.rootPaths) ? tw.rootPaths : [];
  if (tw.rootPaths !== undefined && !Array.isArray(tw.rootPaths)) return `${base}.rootPaths must be a list`;
  if (rps.length > L.maxRootPaths) return `${base}.rootPaths has ${rps.length} paths (max ${L.maxRootPaths})`;
  for (let i = 0; i < rps.length; i++) {
    if (typeof rps[i] !== 'string' || rps[i].trim() === '' || Buffer.byteLength(rps[i], 'utf8') > 256) {
      return `${base}.rootPaths[${i}] must be 1..256 chars`;
    }
    if (rps[i].includes('[*]')) return `${base}.rootPaths[${i}] must not fan out ([*])`;
  }
  if (!dslV2IntIn(tw.maxDepth ?? 0, 0, L.maxDepth)) return `${base}.maxDepth (${tw.maxDepth}) out of range 0..${L.maxDepth}`;
  if (!dslV2IntIn(tw.maxNodes ?? 0, 0, L.maxNodes)) return `${base}.maxNodes (${tw.maxNodes}) out of range 0..${L.maxNodes}`;
  if (tw.includeRoot !== undefined && typeof tw.includeRoot !== 'boolean') return `${base}.includeRoot must be a boolean`;
  if (tw.walkObjectFields !== undefined && typeof tw.walkObjectFields !== 'boolean') return `${base}.walkObjectFields must be a boolean`;
  if (tw.walkArrays !== undefined && typeof tw.walkArrays !== 'boolean') return `${base}.walkArrays must be a boolean`;
  const ck = tw.childrenKey ?? '';
  if (ck === '' && tw.walkObjectFields !== true) return `${base} requires childrenKey or walkObjectFields`;
  if (tw.walkArrays === true && tw.walkObjectFields !== true) return `${base}.walkArrays requires walkObjectFields`;
  if (typeof ck !== 'string' || Buffer.byteLength(ck, 'utf8') > 64 || (ck !== '' && ck.trim() === '')) {
    return `${base}.childrenKey must be 1..64 chars when set`;
  }
  const ok = tw.orderKey ?? '';
  if (ok !== '') {
    if (ck === '') return `${base}.orderKey requires childrenKey`;
    if (typeof ok !== 'string' || ok.trim() === '' || Buffer.byteLength(ok, 'utf8') > 64) return `${base}.orderKey must be 1..64 chars`;
  }
  const sks = Array.isArray(tw.skipKeys) ? tw.skipKeys : [];
  if (tw.skipKeys !== undefined && !Array.isArray(tw.skipKeys)) return `${base}.skipKeys must be a list`;
  if (sks.length > L.maxSkipKeys) return `${base}.skipKeys has ${sks.length} entries (max ${L.maxSkipKeys})`;
  for (let i = 0; i < sks.length; i++) {
    if (typeof sks[i] !== 'string' || sks[i] === '' || Buffer.byteLength(sks[i], 'utf8') > 64) return `${base}.skipKeys[${i}] must be 1..64 chars`;
  }
  const sps = Array.isArray(tw.skipKeyPrefixes) ? tw.skipKeyPrefixes : [];
  if (tw.skipKeyPrefixes !== undefined && !Array.isArray(tw.skipKeyPrefixes)) return `${base}.skipKeyPrefixes must be a list`;
  if (sps.length > L.maxSkipPrefixes) return `${base}.skipKeyPrefixes has ${sps.length} entries (max ${L.maxSkipPrefixes})`;
  for (let i = 0; i < sps.length; i++) {
    if (typeof sps[i] !== 'string' || sps[i] === '' || Buffer.byteLength(sps[i], 'utf8') > 32) return `${base}.skipKeyPrefixes[${i}] must be 1..32 chars`;
  }
  const rq = tw.requireKey ?? '';
  if (typeof rq !== 'string' || Buffer.byteLength(rq, 'utf8') > 64 || (rq !== '' && rq.trim() === '')) {
    return `${base}.requireKey must be 1..64 chars when set`;
  }
  if (cp.asArray === true || cp.scalarRows === true || (cp.tupleRows !== undefined && cp.tupleRows !== null)) {
    return `${base} cannot be combined with asArray, scalarRows or tupleRows`;
  }
  return '';
}

/** `collections.<name>.join` checks shared with Go `dsl.ValidateCollectionJoin`. */
export function validateCollectionJoinV2(name, j, cols) {
  if (j === undefined || j === null) return '';
  const base = `collections.${name}.join`;
  if (typeof j !== 'object' || Array.isArray(j)) return `${base} must be an object`;
  const from = typeof j.fromCollection === 'string' ? j.fromCollection : '';
  if (from.trim() === '') return `${base}.fromCollection is required`;
  if (from === name) return `${base}.fromCollection cannot reference itself`;
  if (!Object.prototype.hasOwnProperty.call(cols, from)) return `${base}.fromCollection ${JSON.stringify(from)} is not a declared collection`;
  const kf = typeof j.keyField === 'string' ? j.keyField : '';
  if (kf.trim() === '' || Buffer.byteLength(kf, 'utf8') > 256 || kf.includes('[*]')) {
    return `${base}.keyField must be a plain path of 1..256 chars`;
  }
  const ff = typeof j.foreignField === 'string' ? j.foreignField : '';
  if (ff.trim() === '' || Buffer.byteLength(ff, 'utf8') > 256 || ff.includes('[*]')) {
    return `${base}.foreignField must be a plain path of 1..256 chars`;
  }
  if (j.keyPattern !== undefined && j.keyPattern !== '') {
    if (typeof j.keyPattern !== 'string' || Buffer.byteLength(j.keyPattern, 'utf8') > 512) {
      return `${base}.keyPattern: regex pattern must be 1..512 bytes`;
    }
    if (/\\(\d|k<)|\(\?(?:=|!|<=|<!)/.test(j.keyPattern)) {
      return `${base}.keyPattern: backreferences and lookaround are forbidden`;
    }
  }
  if (j.ignoreCase !== undefined && typeof j.ignoreCase !== 'boolean') return `${base}.ignoreCase must be a boolean`;
  const into = typeof j.intoField === 'string' ? j.intoField : '';
  if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(into) || into.length > 64) {
    return `${base}.intoField must be an identifier of at most 64 chars`;
  }
  return '';
}

export const DSL_V2_PARSE_JSON_FIELDS_LIMITS = Object.freeze({
  maxFields: 4,
  maxNameLen: 64,
  maxPathLen: 256,
});

/** `source.json.parseJsonFields` checks shared with Go `dsl.ValidateParseJSONFields` ('' when valid or unused). */
export function validateJsonParseJsonFieldsV2(fields) {
  if (fields === undefined || fields === null) return '';
  const L = DSL_V2_PARSE_JSON_FIELDS_LIMITS;
  const base = 'source.json.parseJsonFields';
  if (!Array.isArray(fields)) return `${base} must be a list`;
  if (fields.length > L.maxFields) return `${base}: at most ${L.maxFields} fields`;
  const seen = new Set();
  for (let i = 0; i < fields.length; i++) {
    const pf = fields[i] ?? {};
    const ctx = `${base}[${i}]`;
    const path = typeof pf.path === 'string' ? pf.path : '';
    if (path.trim() === '') return `${ctx}.path is required`;
    if (Buffer.byteLength(path, 'utf8') > L.maxPathLen) return `${ctx}.path must be <= ${L.maxPathLen} chars`;
    if (path.includes('[*]')) return `${ctx}.path must not fan out ([*])`;
    const into = typeof pf.intoField === 'string' ? pf.intoField : '';
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(into) || into.length > L.maxNameLen) {
      return `${ctx}.intoField: must be an identifier of at most ${L.maxNameLen} chars`;
    }
    if (seen.has(into)) return `${ctx}.intoField: duplicate target field`;
    seen.add(into);
  }
  return '';
}

// `source.xml.mode: tree` bounds (PRIMITIVES-RFC P12 XML tree source). Mirrors
// `internal/extract/dsl/xml_tree.go` (`MaxXMLTreeBytes`, `MaxXMLTreeDepth`, `MaxXMLTreeNodes`, `MaxXMLTreeAttrs`,
// `MaxXMLTreeNameLen`, `MaxXMLTreeNames`, `MaxXMLTreeNamespaces`, `MaxXMLTreeSelects`, `MaxXMLTreeSepLen`,
// `MaxXMLItems`); hub/test/adapter-dsl-xml-tree.test.ts keeps the two in sync.
export const DSL_V2_XML_TREE_LIMITS = Object.freeze({
  maxBytes: 4 * 1024 * 1024,
  maxDepth: 32,
  maxNodes: 50000,
  maxAttrs: 64,
  maxNameLen: 128,
  maxNames: 64,
  maxNamespaces: 16,
  maxSelects: 8,
  maxAncestorFields: 4,
  maxSelectItems: 1000,
  maxSepLen: 8,
  maxOutputNameLen: 64,
});

const dslV2XmlTreeKeyOK = (s) => {
  const L = DSL_V2_XML_TREE_LIMITS;
  if (typeof s !== 'string' || s === '' || Buffer.byteLength(s, 'utf8') > 2 * L.maxNameLen + 1) return false;
  const parts = s.split(':');
  if (parts.length > 2) return false;
  return parts.every((p) => p !== '' && Buffer.byteLength(p, 'utf8') <= L.maxNameLen && /^[A-Za-z_\u0080-￿][A-Za-z0-9_\-\u0080-￿]*$/.test(p));
};

/**
 * `source.xml` tree-mode checks shared with Go `dsl.ValidateXMLTree` ('' when valid or unused). Messages are relative
 * to the spec (`source.xml.tree.maxDepth must be 0..32`); both validators run
 * internal/extract/dsl/testdata/xml_tree_validation_cases.json.
 */
export function validateXmlTreeV2(xs) {
  if (xs === undefined || xs === null || typeof xs !== 'object') return '';
  const L = DSL_V2_XML_TREE_LIMITS;
  const base = 'source.xml';
  if (xs.mode !== 'tree') {
    if (xs.tree !== undefined && xs.tree !== null) return `${base}.tree requires mode tree`;
    return '';
  }
  const nonEmpty = (v) => v !== undefined && v !== null && v !== '' && v !== 0 &&
    !(Array.isArray(v) && v.length === 0) && !(typeof v === 'object' && !Array.isArray(v) && Object.keys(v).length === 0);
  if (['itemTags', 'fields', 'firstItemVars', 'maxItems', 'channelTitleFallbackParam', 'intoField', 'namespaces'].some((k) => nonEmpty(xs[k]))) {
    return `${base}: mode tree takes only requireAnyTags and tree`;
  }
  const t = xs.tree;
  if (t === undefined || t === null) return '';
  const ctx = `${base}.tree`;
  if (!dslV2IntIn(t.maxBytes, 0, L.maxBytes)) return `${ctx}.maxBytes must be 0..${L.maxBytes}`;
  if (!dslV2IntIn(t.maxDepth, 0, L.maxDepth)) return `${ctx}.maxDepth must be 0..${L.maxDepth}`;
  if (!dslV2IntIn(t.maxNodes, 0, L.maxNodes)) return `${ctx}.maxNodes must be 0..${L.maxNodes}`;
  if (!dslV2IntIn(t.maxAttrs, 0, L.maxAttrs)) return `${ctx}.maxAttrs must be 0..${L.maxAttrs}`;
  const nsKeys = dslV2SortedKeys(t.namespaces);
  if (nsKeys.length > L.maxNamespaces) return `${ctx}.namespaces: at most ${L.maxNamespaces} prefixes`;
  for (const p of nsKeys) {
    if (!dslV2XmlTreeKeyOK(p) || p.includes(':')) return `${ctx}.namespaces.${p}: prefix must be an XML name without ':'`;
    const uri = typeof t.namespaces[p] === 'string' ? t.namespaces[p].trim() : '';
    if (uri === '' || Buffer.byteLength(uri, 'utf8') > 512) return `${ctx}.namespaces.${p}: URI must be 1..512 chars`;
  }
  const checkNames = (field, names) => {
    const list = Array.isArray(names) ? names : [];
    if (list.length > L.maxNames) return `${ctx}.${field}: at most ${L.maxNames} names`;
    for (let i = 0; i < list.length; i++) {
      if (!dslV2XmlTreeKeyOK(list[i])) return `${ctx}.${field}[${i}]: ${JSON.stringify(String(list[i]))} is not an element key`;
    }
    return '';
  };
  let msg = checkNames('alwaysArray', t.alwaysArray);
  if (msg) return msg;
  const mixed = dslV2SortedKeys(t.mixedText);
  if (mixed.length > L.maxNames) return `${ctx}.mixedText: at most ${L.maxNames} names`;
  for (const k of mixed) {
    if (!dslV2XmlTreeKeyOK(k)) return `${ctx}.mixedText: ${JSON.stringify(k)} is not an element key`;
    const sep = typeof t.mixedText[k] === 'string' ? t.mixedText[k] : '';
    if (Buffer.byteLength(sep, 'utf8') > L.maxSepLen) return `${ctx}.mixedText.${k}: separator must be <= ${L.maxSepLen} bytes`;
  }
  const keyAttrs = dslV2SortedKeys(t.keyAttr);
  if (keyAttrs.length > L.maxNames) return `${ctx}.keyAttr: at most ${L.maxNames} names`;
  for (const k of keyAttrs) {
    if (!dslV2XmlTreeKeyOK(k)) return `${ctx}.keyAttr: ${JSON.stringify(k)} is not an element key`;
    const attr = typeof t.keyAttr[k] === 'string' ? t.keyAttr[k] : '';
    if (!dslV2XmlTreeKeyOK(attr)) return `${ctx}.keyAttr.${k}: ${JSON.stringify(attr)} is not an attribute name`;
  }
  const sels = dslV2SortedKeys(t.select);
  if (sels.length > L.maxSelects) return `${ctx}.select: at most ${L.maxSelects} outputs`;
  for (const name of sels) {
    const sel = t.select[name] ?? {};
    if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(name) || name.length > L.maxOutputNameLen) {
      return `${ctx}.select.${name}: output name must be an identifier of at most ${L.maxOutputNameLen} chars`;
    }
    if (!Array.isArray(sel.tags) || sel.tags.length === 0) return `${ctx}.select.${name}.tags is required`;
    msg = checkNames(`select.${name}.tags`, sel.tags);
    if (msg) return msg;
    if (!dslV2IntIn(sel.maxItems, 0, L.maxSelectItems)) return `${ctx}.select.${name}.maxItems must be 0..${L.maxSelectItems}`;
    const anc = sel.ancestorFields;
    if (anc !== undefined && anc !== null) {
      if (typeof anc !== 'object' || Array.isArray(anc)) return `${ctx}.select.${name}.ancestorFields must be a map`;
      const ancNames = dslV2SortedKeys(anc);
      if (ancNames.length > L.maxAncestorFields) return `${ctx}.select.${name}.ancestorFields: at most ${L.maxAncestorFields} fields`;
      for (const afName of ancNames) {
        if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(afName) || afName.length > L.maxOutputNameLen) {
          return `${ctx}.select.${name}.ancestorFields.${afName}: field name must be an identifier of at most ${L.maxOutputNameLen} chars`;
        }
        const af = anc[afName] ?? {};
        const afTag = typeof af.tag === 'string' ? af.tag : '';
        const afField = typeof af.field === 'string' ? af.field : '';
        if (!dslV2XmlTreeKeyOK(afTag)) {
          return `${ctx}.select.${name}.ancestorFields.${afName}.tag: ${JSON.stringify(afTag)} is not an element key`;
        }
        if (!dslV2XmlTreeKeyOK(afField)) {
          return `${ctx}.select.${name}.ancestorFields.${afName}.field: ${JSON.stringify(afField)} is not an element key`;
        }
      }
    }
  }
  return '';
}

function validateAutoColumnsKeySourceV2(scope, src, labelsPath) {
  const L = DSL_V2_AUTO_COLUMNS_LIMITS;
  const from = src?.from;
  if (typeof from !== 'string' || !DSL_V2_AUTO_COLUMNS_FROM.has(from)) {
    return `${scope}.from ${JSON.stringify(String(from ?? ''))} must be one of firstRowKeys, unionKeysFirstN, labels, headerRow`;
  }
  if (from === 'labels' && String(labelsPath ?? '').trim() === '') return `${scope}.from labels requires autoColumns.labelsPath`;
  const firstN = src.firstN ?? 0;
  if (!dslV2IntIn(firstN, 0, L.maxFirstN)) return `${scope}.firstN (${firstN}) out of range 0..${L.maxFirstN}`;
  if (firstN > 0 && from !== 'unionKeysFirstN') return `${scope}.firstN only applies to from unionKeysFirstN`;
  // DSL v2 batch 18: `order: document` keeps firstRowKeys in source order (Go AutoColumnsOrderDocument).
  const order = src.order ?? '';
  if (order !== '' && order !== 'document') return `${scope}.order ${JSON.stringify(String(order))} must be document`;
  if (order !== '' && from !== 'firstRowKeys') return `${scope}.order only applies to from firstRowKeys`;
  const pin = Array.isArray(src.pinFirst) ? src.pinFirst : [];
  if (pin.length > L.maxListEntries) return `${scope}.pinFirst has ${pin.length} keys (max ${L.maxListEntries})`;
  for (const k of pin) {
    if (typeof k !== 'string' || k.trim() === '') return `${scope}.pinFirst keys must be non-empty`;
  }
  const ex = src.exclude;
  if (ex) {
    const prefixes = Array.isArray(ex.prefixes) ? ex.prefixes : [];
    const keys = Array.isArray(ex.keys) ? ex.keys : [];
    if (prefixes.length > L.maxListEntries) return `${scope}.exclude.prefixes has ${prefixes.length} entries (max ${L.maxListEntries})`;
    if (keys.length > L.maxListEntries) return `${scope}.exclude.keys has ${keys.length} entries (max ${L.maxListEntries})`;
    for (const p of prefixes) {
      if (typeof p !== 'string' || p === '') return `${scope}.exclude.prefixes entries must be non-empty`;
    }
    for (const k of keys) {
      if (typeof k !== 'string' || k === '') return `${scope}.exclude.keys entries must be non-empty`;
    }
  }
  return '';
}

/** P7 section `autoColumns` checks shared with Go `dsl.ValidateSectionAutoColumns` ('' when valid or unused). */
export function validateSectionAutoColumnsV2(sec) {
  const ac = sec?.autoColumns;
  if (ac === undefined || ac === null) return '';
  const L = DSL_V2_AUTO_COLUMNS_LIMITS;
  if (Array.isArray(sec.columns) && sec.columns.length > 0) return 'autoColumns and columns are mutually exclusive';
  if (sec.itemTemplate || sec.itemBlockTemplate || sec.groupBy !== undefined || sec.subsectionsArrayPath ||
    sec.listArrayPath || sec.textVar || sec.treeComments !== undefined || sec.kvTable !== undefined) {
    return 'autoColumns renders a table: it cannot be combined with itemTemplate, itemBlockTemplate, groupBy, subsectionsArrayPath, listArrayPath, textVar, treeComments or kvTable';
  }
  if (!sec.arrayPath && !sec.singleObjectPath && sec.objectEntries === undefined && sec.parallelArrays === undefined) {
    return 'autoColumns requires a collection-backed section (arrayPath, singleObjectPath, objectEntries or parallelArrays)';
  }
  const primary = { from: ac.from, firstN: ac.firstN, exclude: ac.exclude, pinFirst: ac.pinFirst, order: ac.order };
  let msg = validateAutoColumnsKeySourceV2('autoColumns', primary, ac.labelsPath);
  if (msg) return msg;
  const hasFallback = ac.fallback !== undefined && ac.fallback !== null;
  const headerFallback = String(ac.headerFallback ?? '');
  const defaultFirstHeader = String(ac.defaultFirstHeader ?? '');
  if (ac.from === 'headerRow') {
    if (hasFallback || String(ac.labelsPath ?? '') !== '' || (Array.isArray(ac.pinFirst) && ac.pinFirst.length > 0) ||
      (ac.exclude !== undefined && ac.exclude !== null)) {
      return 'autoColumns.from headerRow cannot be combined with fallback, labelsPath, pinFirst or exclude';
    }
  } else {
    if (headerFallback !== '') {
      return 'autoColumns.headerFallback only applies to from headerRow';
    }
    if (defaultFirstHeader !== '') {
      return 'autoColumns.defaultFirstHeader only applies to from headerRow';
    }
  }
  if (headerFallback.length > DSL_V2_AUTO_COLUMNS_HEADER_FALLBACK_MAX) {
    return `autoColumns.headerFallback must be <= ${DSL_V2_AUTO_COLUMNS_HEADER_FALLBACK_MAX} chars`;
  }
  if (defaultFirstHeader.length > DSL_V2_AUTO_COLUMNS_HEADER_FALLBACK_MAX) {
    return `autoColumns.defaultFirstHeader must be <= ${DSL_V2_AUTO_COLUMNS_HEADER_FALLBACK_MAX} chars`;
  }
  if (hasFallback && ac.fallback.from === 'headerRow') {
    return 'autoColumns.fallback.from headerRow is not supported (headerRow is a primary source only)';
  }
  if (hasFallback) {
    msg = validateAutoColumnsKeySourceV2('autoColumns.fallback', ac.fallback, ac.labelsPath);
    if (msg) return msg;
  }
  const documentOrder = ac.order === 'document' || (hasFallback && ac.fallback.order === 'document');
  const arrayPath = String(sec.arrayPath ?? '');
  const singleObjectPath = String(sec.singleObjectPath ?? '');
  if (documentOrder && ((arrayPath === '' && singleObjectPath === '') || arrayPath.includes('[') || singleObjectPath.includes('['))) {
    return 'autoColumns.order document requires a plain arrayPath or singleObjectPath (no [*] fan-out or [n] index)';
  }
  const labelsPath = String(ac.labelsPath ?? '');
  if (labelsPath.length > 256) return 'autoColumns.labelsPath must be <= 256 chars';
  if (labelsPath.includes('[*]')) return 'autoColumns.labelsPath must be a plain path (no [*] fan-out)';
  if (ac.labelField !== undefined && ac.labelField !== '') {
    if (labelsPath.trim() === '') return 'autoColumns.labelField requires autoColumns.labelsPath';
    if (typeof ac.labelField !== 'string' || ac.labelField.length > 64 || /[[*]/.test(ac.labelField)) {
      return 'autoColumns.labelField must be a plain path <= 64 chars';
    }
  }
  if (!dslV2IntIn(ac.maxCols ?? 0, 0, L.maxCols)) return `autoColumns.maxCols (${ac.maxCols}) out of range 0..${L.maxCols}`;
  if (!dslV2IntIn(ac.headerMaxChars ?? 0, 0, L.maxChars)) {
    return `autoColumns.headerMaxChars (${ac.headerMaxChars}) out of range 0..${L.maxChars}`;
  }
  if (!dslV2IntIn(ac.cellMaxChars ?? 0, 0, L.maxChars)) return `autoColumns.cellMaxChars (${ac.cellMaxChars}) out of range 0..${L.maxChars}`;
  if (ac.emptyValue !== undefined && String(ac.emptyValue).length > 64) return 'autoColumns.emptyValue must be <= 64 chars';
  const r = ac.records;
  if (r !== undefined && r !== null) {
    const keys = r.keys ?? '';
    if (keys !== '' && keys !== 'columns' && keys !== 'row' && keys !== 'headers' && keys !== 'headersSnake') {
      return `autoColumns.records.keys ${JSON.stringify(String(keys))} must be columns, row, headers or headersSnake`;
    }
    const col0Key = r.col0Key ?? '';
    if (col0Key !== '') {
      if (keys !== 'headers' && keys !== 'headersSnake') {
        return 'autoColumns.records.col0Key only applies to keys headers or headersSnake';
      }
      if (typeof col0Key !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(col0Key) ||
        col0Key === '__proto__' || col0Key === 'constructor' || col0Key === 'prototype') {
        return 'autoColumns.records.col0Key must be a 1..64-char ASCII identifier';
      }
    }
    const maxFields = r.maxFields ?? 0;
    if (!dslV2IntIn(maxFields, 0, L.maxRecordFields)) {
      return `autoColumns.records.maxFields (${maxFields}) out of range 0..${L.maxRecordFields}`;
    }
    if (maxFields > 0 && keys !== 'row') return 'autoColumns.records.maxFields only applies to keys row';
    if (!dslV2IntIn(r.maxChars ?? 0, 0, L.maxChars)) return `autoColumns.records.maxChars (${r.maxChars}) out of range 0..${L.maxChars}`;
    if (r.keepEmptyValues !== undefined && typeof r.keepEmptyValues !== 'boolean') {
      return 'autoColumns.records.keepEmptyValues must be a boolean';
    }
  }
  return '';
}

// P11 line-reader bounds (PRIMITIVES-RFC). Mirrors `internal/extract/dsl/line_readers.go` and the delimited caps in
// `types.go`; hub/test/adapter-dsl-line-readers.test.ts keeps the two in sync.
export const DSL_V2_LINE_READER_LIMITS = Object.freeze({
  maxDelimitedRows: 2000,
  maxDelimitedBytes: 2097152,
  maxDelimitedCols: 64,
  maxDelimitedSkipRows: 16,
  maxDelimitedNullValues: 8,
  maxDelimitedNullValueBytes: 16,
  maxDelimitedHeaderFirstCells: 8,
  maxDelimitedHeaderFallbackKeys: 4,
  maxTextLines: 5000,
  maxListEntries: 16,
  maxPrefixBytes: 64,
  maxSkipBlocks: 8,
  maxFields: 8,
  maxAllowKeys: 64,
  maxLineBytes: 65536,
  maxRejectChars: 32,
  maxSectionRecordLimit: 500,
});
export const DSL_V2_TEXT_MODES = new Set(['plain', 'yaml_frontmatter_card', 'code_or_markdown_by_path', 'lines', 'keyValue']);
const LINE_READER_RESERVED_FIELDS = new Set(['text', 'line', 'rowCount', 'linesTruncated', 'lines']);
const DELIMITED_RESERVED_FIELDS = new Set(['headers', 'skippedRows', 'rowCount', 'matchedRows', 'partialLastLine', 'scanTruncated', 'bodyBytes']);
const utf8Len = (v) => Buffer.byteLength(String(v), 'utf8');

function validateLineReaderListV2(scope, list, max) {
  const arr = Array.isArray(list) ? list : [];
  if (arr.length > max) return `${scope} has ${arr.length} entries (max ${max})`;
  for (const p of arr) {
    if (typeof p !== 'string' || p === '' || utf8Len(p) > DSL_V2_LINE_READER_LIMITS.maxPrefixBytes) {
      return `${scope} entries must be 1..${DSL_V2_LINE_READER_LIMITS.maxPrefixBytes} bytes`;
    }
  }
  return '';
}

const goQuote = (v) => JSON.stringify(String(v ?? ''));

/** P11 `source.delimited` / `source.text` checks shared with Go `dsl.ValidateLineReaderSource` ('' when valid or unused). */
export function validateLineReaderSourceV2(source) {
  const L = DSL_V2_LINE_READER_LIMITS;
  const dl = source?.delimited;
  if (dl !== undefined && dl !== null) {
    const sep = dl.sep ?? '';
    if (!['', ',', '\t', ';', '|'].includes(sep)) return `source.delimited.sep ${goQuote(sep)} must be one of , \\t ; |`;
    if (!dslV2IntIn(dl.maxRows ?? 0, 0, L.maxDelimitedRows)) return `source.delimited.maxRows (${dl.maxRows}) out of range 0..${L.maxDelimitedRows}`;
    if (!dslV2IntIn(dl.maxBytes ?? 0, 0, L.maxDelimitedBytes)) return `source.delimited.maxBytes (${dl.maxBytes}) out of range 0..${L.maxDelimitedBytes}`;
    const cols = Array.isArray(dl.columns) ? dl.columns : [];
    if (cols.length > L.maxDelimitedCols) return `source.delimited.columns has ${cols.length} entries (max ${L.maxDelimitedCols})`;
    const hc = dl.headerCase ?? '';
    if (hc !== '' && hc !== 'lower') return `source.delimited.headerCase ${goQuote(hc)} must be empty or lower`;
    let msg = validateLineReaderListV2('source.delimited.requireHeaders', dl.requireHeaders, L.maxListEntries);
    if (msg) return msg;
    msg = validateLineReaderListV2('source.delimited.requireAnyHeaders', dl.requireAnyHeaders, L.maxListEntries);
    if (msg) return msg;
    if (!dslV2IntIn(dl.minColumns ?? 0, 0, L.maxDelimitedCols)) return `source.delimited.minColumns (${dl.minColumns}) out of range 0..${L.maxDelimitedCols}`;
    if (!dslV2IntIn(dl.minNonEmptyCells ?? 0, 0, L.maxDelimitedCols)) return `source.delimited.minNonEmptyCells (${dl.minNonEmptyCells}) out of range 0..${L.maxDelimitedCols}`;
    const cm = dl.comment ?? '';
    if (cm !== '') {
      const c = cm.charCodeAt(0);
      if (cm.length !== 1 || c <= 0x20 || c > 0x7e || cm === '"' || cm === (sep || ',')) {
        return 'source.delimited.comment must be one printable ASCII character other than the quote and the separator';
      }
    }
    if (!dslV2IntIn(dl.skipRows ?? 0, 0, L.maxDelimitedSkipRows)) return `source.delimited.skipRows (${dl.skipRows}) out of range 0..${L.maxDelimitedSkipRows}`;
    if (String(dl.intoField ?? '').length > 64) return 'source.delimited.intoField must be <= 64 chars';
    if (dl.disableQuotes !== undefined && typeof dl.disableQuotes !== 'boolean') {
      return 'source.delimited.disableQuotes must be a boolean';
    }
    if (dl.skipShortRows !== undefined && typeof dl.skipShortRows !== 'boolean') {
      return 'source.delimited.skipShortRows must be a boolean';
    }
    if (dl.disableQuotes === true && dl.strictQuotes === true) {
      return 'source.delimited.disableQuotes and strictQuotes are mutually exclusive';
    }
    if (dl.nullValues !== undefined) {
      if (!Array.isArray(dl.nullValues)) return 'source.delimited.nullValues must be a list';
      if (dl.nullValues.length > L.maxDelimitedNullValues) {
        return `source.delimited.nullValues has ${dl.nullValues.length} entries (max ${L.maxDelimitedNullValues})`;
      }
      for (const nv of dl.nullValues) {
        if (typeof nv !== 'string' || nv === '' || utf8Len(nv) > L.maxDelimitedNullValueBytes) {
          return `source.delimited.nullValues entries must be 1..${L.maxDelimitedNullValueBytes} bytes`;
        }
      }
    }
    const hfc = Array.isArray(dl.headerFirstCell) ? dl.headerFirstCell : [];
    if (dl.headerFirstCell !== undefined && !Array.isArray(dl.headerFirstCell)) {
      return 'source.delimited.headerFirstCell must be a list';
    }
    if (hfc.length > 0) {
      if (cols.length > 0 || dl.header === false) {
        return 'source.delimited.headerFirstCell cannot be combined with columns or header: false';
      }
      msg = validateLineReaderListV2('source.delimited.headerFirstCell', hfc, L.maxDelimitedHeaderFirstCells);
      if (msg) return msg;
    }
    const pf = dl.preambleField ?? '';
    if (pf !== '') {
      if (typeof pf !== 'string') return 'source.delimited.preambleField must be a string';
      if (hfc.length === 0) return 'source.delimited.preambleField requires headerFirstCell';
      const into = (dl.intoField ?? '') !== '' ? dl.intoField : 'rows';
      if (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(pf) || pf === into || DELIMITED_RESERVED_FIELDS.has(pf)) {
        return `source.delimited.preambleField ${goQuote(pf)} must be a non-reserved identifier`;
      }
    }
    const hfk = Array.isArray(dl.headerFallbackKeys) ? dl.headerFallbackKeys : [];
    if (dl.headerFallbackKeys !== undefined && !Array.isArray(dl.headerFallbackKeys)) {
      return 'source.delimited.headerFallbackKeys must be a list';
    }
    if (hfk.length > 0) {
      if (pf === '') return 'source.delimited.headerFallbackKeys requires preambleField';
      msg = validateLineReaderListV2('source.delimited.headerFallbackKeys', hfk, L.maxDelimitedHeaderFallbackKeys);
      if (msg) return msg;
    }
  }
  const tx = source?.text;
  if (tx === undefined || tx === null) return '';
  const mode = tx.mode ?? '';
  if (mode !== '' && !DSL_V2_TEXT_MODES.has(mode)) {
    return `source.text.mode ${goQuote(mode)} must be one of plain, yaml_frontmatter_card, code_or_markdown_by_path, lines, keyValue`;
  }
  const lr = tx.lines;
  if (lr === undefined || lr === null) return '';
  if (mode !== 'lines' && mode !== 'keyValue') return 'source.text.lines requires mode lines or keyValue';
  if (!dslV2IntIn(lr.maxLines ?? 0, 0, L.maxTextLines)) return `source.text.lines.maxLines (${lr.maxLines}) out of range 0..${L.maxTextLines}`;
  let msg = validateLineReaderListV2('source.text.lines.commentPrefixes', lr.commentPrefixes, L.maxListEntries);
  if (msg) return msg;
  msg = validateLineReaderListV2('source.text.lines.stripPrefixes', lr.stripPrefixes, L.maxListEntries);
  if (msg) return msg;
  const blocks = Array.isArray(lr.skipBlocks) ? lr.skipBlocks : [];
  if (blocks.length > L.maxSkipBlocks) return `source.text.lines.skipBlocks has ${blocks.length} entries (max ${L.maxSkipBlocks})`;
  for (const [i, b] of blocks.entries()) {
    const start = String(b?.start ?? '');
    if (start === '' || utf8Len(start) > L.maxPrefixBytes || utf8Len(b?.end ?? '') > L.maxPrefixBytes) {
      return `source.text.lines.skipBlocks[${i}] start must be 1..${L.maxPrefixBytes} bytes and end at most ${L.maxPrefixBytes} bytes`;
    }
  }
  if (utf8Len(lr.rejectChars ?? '') > L.maxRejectChars) return `source.text.lines.rejectChars must be <= ${L.maxRejectChars} bytes`;
  if (!dslV2IntIn(lr.maxLineBytes ?? 0, 0, L.maxLineBytes)) return `source.text.lines.maxLineBytes (${lr.maxLineBytes}) out of range 0..${L.maxLineBytes}`;
  if (String(lr.intoField ?? '').length > 64) return 'source.text.lines.intoField must be <= 64 chars';
  const setList = Array.isArray(lr.set) ? lr.set : [];
  const stickyList = Array.isArray(lr.sticky) ? lr.sticky : [];
  if (mode === 'lines') {
    if ((lr.sep ?? '') !== '' || (lr.keyCase ?? '') !== '' || (lr.allowKeys ?? []).length > 0 || (lr.blocks ?? '') !== '' ||
      (lr.newBlockOnRepeat ?? []).length > 0) {
      return 'source.text.lines: sep, keyCase, allowKeys, blocks and newBlockOnRepeat only apply to mode keyValue';
    }
    for (const [name, list] of [['set', setList], ['sticky', stickyList]]) {
      if (list.length > L.maxFields) return `source.text.lines.${name} has ${list.length} entries (max ${L.maxFields})`;
      for (const [i, pf] of list.entries()) {
        const prefix = String(pf?.prefix ?? '');
        if (prefix === '' || utf8Len(prefix) > L.maxPrefixBytes) return `source.text.lines.${name}[${i}].prefix must be 1..${L.maxPrefixBytes} bytes`;
        const field = String(pf?.field ?? '');
        if (!/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(field) || LINE_READER_RESERVED_FIELDS.has(field) || field === (lr.intoField ?? '')) {
          return `source.text.lines.${name}[${i}].field ${goQuote(field)} must be an identifier other than text, line, rowCount, linesTruncated, lines and intoField`;
        }
      }
    }
    return '';
  }
  if (setList.length > 0 || stickyList.length > 0) return 'source.text.lines: set and sticky only apply to mode lines';
  const sepKV = String(lr.sep ?? '');
  if (utf8Len(sepKV) > L.maxPrefixBytes || sepKV.trim() !== sepKV) {
    return `source.text.lines.sep must be at most ${L.maxPrefixBytes} bytes with no surrounding whitespace`;
  }
  const kc = lr.keyCase ?? '';
  if (kc !== '' && kc !== 'lower') return `source.text.lines.keyCase ${goQuote(kc)} must be empty or lower`;
  msg = validateLineReaderListV2('source.text.lines.allowKeys', lr.allowKeys, L.maxAllowKeys);
  if (msg) return msg;
  const bl = lr.blocks ?? '';
  if (bl !== '' && bl !== 'blank') return `source.text.lines.blocks ${goQuote(bl)} must be empty or blank`;
  msg = validateLineReaderListV2('source.text.lines.newBlockOnRepeat', lr.newBlockOnRepeat, L.maxListEntries);
  if (msg) return msg;
  if ((lr.newBlockOnRepeat ?? []).length > 0 && bl === '') return 'source.text.lines.newBlockOnRepeat requires blocks blank';
  return '';
}

// PRIMITIVES-RFC P3 bounds (mirrors dsl.MaxConditionDepth / MaxConditionLeaves / MaxConditionRegexBytes).
export const DSL_V2_CONDITION_MAX_DEPTH = 3;
export const DSL_V2_CONDITION_MAX_LEAVES = 16;
export const DSL_V2_CONDITION_MAX_REGEX_BYTES = 512;

// P4 `each` bounds (mirror internal/extract/dsl/each.go).
export const DSL_V2_EACH_MAX_DEPTH = 2;
// PRIMITIVES-RFC P28 cap; equal to dsl.MaxEachVars.
export const DSL_V2_EACH_MAX_VARS = 16;
const DSL_V2_EACH_CONFLICT_KEYS = ['subField', 'subFieldsJoin', 'domObjectScalar', 'preferWhere', 'firstNonMatchingKey', 'nestedSubValues'];
export const DSL_V2_EACH_VALUE_FORMATS = new Set([
  'raw_scalar', 'int_comma', 'usd_compact', 'usd_per_million_tokens', 'date_parts',
  'array_len', 'array_len_comma', 'object_keys', 'epoch_sec_date', 'epoch_ms_date',
  'bytes_human', 'inverted_abstract', 'gitlab_blob_html', 'html_to_md', 'se_markdown',
  'fiscal_mmdd', 'bool_map', 'pubchem_toc',
]);
const DSL_V2_EACH_RAW_STEP_OPS = new Set(['parseJson', 'count', 'sum', 'path']);
const DSL_V2_EACH_PAGE_SCOPED_KEYS = [
  'embeddedPaths', 'jsonLdPaths', 'allMetaKey', 'metaKeys', 'cssText', 'cssAttr', 'cssAllText',
  'cssHtmlToMd', 'mainContentMd', 'regexExtract', 'queryParams', 'urlPathSegment', 'tocHeading',
];

function hasEachKeyValue(v, k) {
  const x = v[k];
  if (x === undefined || x === null || x === false || x === '') return false;
  if (Array.isArray(x)) return x.length > 0;
  return true;
}

// Mirrors dsl.ValidateEachSpec: returns a reason string, or '' when valid.
export function validateEachSpecV2(v, depth = 0) {
  if (!v || typeof v !== 'object') return '';
  if (depth > 0) {
    const k = DSL_V2_EACH_PAGE_SCOPED_KEYS.find((key) => hasEachKeyValue(v, key));
    if (k) return `each: page-scoped selector ${k} is not allowed inside an element scope`;
  }
  const eachVarNames = v.eachVars && typeof v.eachVars === 'object' ? Object.keys(v.eachVars).sort() : [];
  if (v.each === undefined || v.each === null) {
    if (v.dedupe !== undefined && v.dedupe !== null) return 'dedupe requires each';
    if (eachVarNames.length > 0) return 'eachVars requires each';
    if (v.eachEntries === true) return 'eachEntries requires each';
    return '';
  }
  // PRIMITIVES-RFC P28: element-local vars, mirrored from dsl.ValidateEachSpec.
  if (eachVarNames.length > DSL_V2_EACH_MAX_VARS) return `eachVars allows at most ${DSL_V2_EACH_MAX_VARS} entries`;
  for (const name of eachVarNames) {
    const ev = v.eachVars[name] ?? {};
    if (name === '' || name.length > 64 || /[{}.[\]* \t]/.test(name) || name === '_value') {
      return `eachVars: invalid name ${JSON.stringify(name)}`;
    }
    const evVarNames = ev.eachVars && typeof ev.eachVars === 'object' ? Object.keys(ev.eachVars) : [];
    if ((ev.each !== undefined && ev.each !== null) || evVarNames.length > 0 || (ev.dedupe !== undefined && ev.dedupe !== null) || ev.eachEntries === true) {
      return `eachVars.${name}: an element var cannot use each, eachVars or dedupe`;
    }
    if (ev.collectLinks) return `eachVars.${name}: collectLinks is top-level only`;
    const k = DSL_V2_EACH_PAGE_SCOPED_KEYS.find((key) => hasEachKeyValue(ev, key));
    if (k) return `eachVars.${name}: page-scoped selector ${k} is not allowed inside an element scope`;
  }
  if (depth + 1 > DSL_V2_EACH_MAX_DEPTH) return `each: nesting exceeds MaxEachDepth (${DSL_V2_EACH_MAX_DEPTH})`;
  if (!['paths', 'embeddedPaths', 'jsonLdPaths', 'regexSplit'].some((k) => hasEachKeyValue(v, k))) {
    return 'each requires paths, embeddedPaths, jsonLdPaths or regexSplit';
  }
  const conflict = DSL_V2_EACH_CONFLICT_KEYS.find((k) => hasEachKeyValue(v, k));
  if (conflict) return `each cannot be combined with ${conflict}`;
  if (typeof v.format === 'string' && DSL_V2_EACH_VALUE_FORMATS.has(v.format)) return `each cannot be combined with format:${v.format}`;
  const st0 = Array.isArray(v.steps) ? v.steps[0] : undefined;
  if (st0 && DSL_V2_EACH_RAW_STEP_OPS.has(st0.op)) return `each cannot be combined with steps[0].op:${st0.op}`;
  return validateEachSpecV2(v.each, depth + 1);
}

export const DSL_V2_SCHEMA_KEYS = {
  spec: new Set(['dsl', 'defaults', 'guard', 'variants', 'source', 'collections', 'vars', 'emit', 'fallback']),
  defaults: new Set(['guard', 'source', 'collections', 'vars', 'emit', 'section']),
  variant: new Set(['when', 'extract']),
  shapePredicate: new Set([
    'hasPath', 'hasAnyPath', 'nonEmptyObjectPaths', 'pathEquals', 'isArray', 'checkRootArray', 'nonEmptyArray',
    'jsonLdType', 'cssExists', 'probeContains', 'urlPathPrefix', 'urlContains', 'paramEquals', 'condition',
  ]),
  pathEq: new Set(['path', 'value']),
  source: new Set(['kind', 'json', 'html', 'hydration', 'xml', 'delimited', 'text']),
  jsonSource: new Set([
    'embeddedFrom', 'scriptId', 'dataAttr', 'wrapRootArrayAs', 'unwrapFirstArrayElement',
    'rootPath', 'findInArray', 'parallelArrays', 'intoField', 'htmlFragments', 'parseJsonFields', 'resolveRefs',
  ]),
  resolveRef: new Set([
    'scopePaths', 'poolPath', 'poolField', 'poolWhere', 'poolKeyFields', 'poolArrayKeyField',
    'targetFields', 'refKeyFields', 'intoField', 'targetIntoField', 'ignoreCase',
  ]),
  parseJsonField: new Set(['path', 'intoField']),
  htmlFragment: new Set(['path', 'maxBytes', 'selectAll', 'tables', 'dlKv']),
  findInArray: new Set([
    'arrayPath', 'matchField', 'matchFields', 'endsWithField', 'matchTemplate', 'endsWithTemplate', 'ignoreCase',
  ]),
  parallelArrays: new Set(['basePath', 'fields', 'maxItems', 'priorityFilterAfter', 'prefixFilter']),
  prefixFilter: new Set(['field', 'param']),
  priorityFilterAfter: new Set(['index', 'field', 'allowValues']),
  htmlSource: new Set(['jsonLdTypes', 'embeddedBalancedKey', 'selectAll', 'tables', 'dlKv', 'cleanPreset', 'jsonLd', 'jsObjects', 'nuxtData', 'reactSuspense']),
  htmlJsonLd: new Set(['types', 'scriptContains', 'expandItemLists', 'maxNodes', 'exactTypes', 'nested', 'resolveRefs', 'microdata']),
  htmlJsObject: new Set(['locate', 'maxDepth', 'allowArray', 'requirePaths', 'nextFlight']),
  jsObjectLocator: new Set(['anchor', 'assign', 'maxBytes', 'maxOccurrences', 'jsLiteral', 'scriptTag', 'attribute']),
  htmlNuxtData: new Set(['scriptId', 'maxBytes', 'maxObjects']),
  htmlSelectAll: new Set(['css', 'maxItems', 'fields', 'keepEmpty', 'excludeCss', 'withinCss', 'parentHeading', 'labelField']),
  htmlParentHeading: new Set(['parentCss', 'headingCss', 'intoField']),
  htmlFieldRead: new Set(['cssText', 'cssAttr', 'cssAllText', 'cssAllAttr', 'cssHtmlToMd', 'cssHtmlToMdExclude', 'cssHtmlToMdQuotes', 'stripTags', 'cssRichText', 'dlKv']),
  cssRichText: new Set(['selector', 'maxChars']),
  regexSplit: new Set(['template', 'pattern', 'limit']),
  cssAttr: new Set(['selector', 'attr']),
  cssAllText: new Set(['selector', 'limit', 'dedupe', 'join', 'codeFile']),
  cssAllAttr: new Set(['selector', 'attr', 'limit', 'dedupe', 'join']),
  htmlTable: new Set(['css', 'mode', 'headers', 'hasHeader', 'maxRows', 'maxCols', 'minCols', 'normalizeKeys', 'allTables', 'slidingPairs', 'rowHrefField', 'withinFirst', 'minRows', 'nth']),
  htmlDlKv: new Set(['css', 'normalizeKeys']),
  hydrationSource: new Set([
    'scriptId', 'assignPrefixes', 'balancedKey', 'maxBytes', 'maxDepth', 'rootPath', 'wrapRootArrayAs',
  ]),
  xmlSource: new Set([
    'mode', 'requireAnyTags', 'itemTags', 'maxItems', 'namespaces',
    'channelTitleFallbackParam', 'firstItemVars', 'fields', 'intoField', 'tree',
  ]),
  xmlTree: new Set(['maxBytes', 'maxDepth', 'maxNodes', 'maxAttrs', 'foldCase', 'namespaces', 'alwaysArray', 'mixedText', 'keyAttr', 'select']),
  xmlTreeSelect: new Set(['tags', 'maxItems', 'ancestorFields']),
  xmlTreeAncestorField: new Set(['tag', 'field']),
  xmlField: new Set(['tags', 'all', 'join', 'splitColonPart', 'sliceMax', 'stripTags', 'default']),
  delimitedSource: new Set([
    'sep', 'header', 'columns', 'maxRows', 'maxBytes', 'intoField',
    'headerCase', 'requireHeaders', 'requireAnyHeaders', 'minColumns', 'minNonEmptyCells', 'comment', 'skipRows',
    'strictQuotes', 'disableQuotes', 'fixedFields', 'skipShortRows', 'nullValues',
    'headerFirstCell', 'preambleField', 'headerFallbackKeys', 'where', 'dropPartialLastLine',
  ]),
  textSource: new Set(['mode', 'pathParam', 'rejectHtmlSoft404', 'blankLineBeforeFences', 'lines']),
  lineReader: new Set([
    'maxLines', 'commentPrefixes', 'stripPrefixes', 'skipBlocks', 'rejectChars', 'maxLineBytes',
    'set', 'sticky', 'sep', 'keyCase', 'allowKeys', 'blocks', 'newBlockOnRepeat', 'intoField',
  ]),
  lineBlock: new Set(['start', 'end']),
  linePrefixField: new Set(['prefix', 'field']),
  guard: new Set([
    'never', 'requireAnyProbe', 'rejectAnyProbe', 'rejectShellProbe', 'rejectSmallPage', 'rejectWafProbe', 'gateChallengePlatform', 'rejectNegativeShell', 'genericTitles', 'extraNotFoundSubstrings', 'pathExemptions', 'allowMountShell',
    'rejectJsonError', 'rejectStrictJsonError', 'rejectIfFieldTruthy', 'rejectIfAnyFieldTruthy', 'requireFieldEquals', 'requireArrayItemField',
    'requireFields', 'requireAnyFields', 'requireVars', 'requireBulletsOrVars', 'rejectWhen', 'requireWhen', 'fallbackUnlessVars',
  ]),
  smallPageRule: new Set(['maxBytes', 'anyOf', 'unlessAny']),
  arrayFieldGate: new Set(['arrayPath', 'field']),
  objectEntries: new Set(['paths', 'keyField', 'valueField']),
  collection: new Set([
    'arrayPath', 'arrayPaths', 'asArray', 'scalarRows', 'splitSep', 'tupleRows', 'caseInsensitive', 'findArray', 'treeWalk', 'unnest', 'concat', 'join',
    'objectEntries', 'parallelArrays', 'stopWhere', 'filter', 'dedupeBy', 'sort', 'reverse', 'pinFirst', 'limit', 'keepLast',
  ]),
  treeWalk: new Set([
    'rootPaths', 'maxDepth', 'maxNodes', 'includeRoot', 'childrenKey', 'orderKey',
    'walkObjectFields', 'walkArrays', 'skipKeys', 'skipKeyPrefixes', 'requireKey',
  ]),
  collectionJoin: new Set(['fromCollection', 'keyField', 'foreignField', 'keyPattern', 'ignoreCase', 'intoField']),
  tupleRows: new Set([
    'headerFromFirstRow', 'columnsPath', 'emptyHeaderFallback', 'defaultFirstHeader', 'defaultHeaderFallback',
    'maxCols', 'headerMaxChars', 'tupleField', 'intoField', 'minLength',
  ]),
  pinFirst: new Set(['when', 'fromCollection', 'keyField']),
  findArray: new Set(['keys', 'descend', 'itemKeys', 'maxDepth']),
  unnest: new Set(['childPath', 'parentFields', 'keyField', 'keepParent', 'includeParent', 'scalarRows']),
  filter: new Set([
    'all', 'any', 'requireField', 'excludeFieldPrefix', 'excludeFieldSuffixes', 'tagFilterParam',
  ]),
  condition: new Set(['field', 'fields', 'var', 'op', 'value', 'valueVar', 'values', 'num', 'ignoreCase', 'caseInsensitive', 'fieldTypes', 'not', 'all', 'any']),
  fieldPrefixFilter: new Set(['field', 'prefix']),
  fieldSuffixesFilter: new Set(['field', 'suffixes']),
  tagFilterParam: new Set(['param', 'skipIfEquals', 'tagsField']),
  dedupe: new Set([
    'keyPaths', 'mergeTextPaths', 'mergeTargetField', 'mergeSep',
    'mergeLimit', 'orBoolPaths', 'orBoolTargetField',
  ]),
  sortKey: new Set(['field', 'paths', 'when', 'dir', 'type', 'order', 'pattern', 'plainMaxChars']),
  groupBy: new Set(['field', 'defaultGroup', 'maxGroups', 'headingTemplate', 'compactHeading']),
  varSpec: new Set([
    'paths', 'caseInsensitive', 'lenOf', 'coalesceVars', 'literal', 'queryParams', 'urlPathSegment', 'firstMatchingObjectKey',
    'dynamicKeyPath', 'nestedSubValues', 'tocHeading',
    'findInArrayLang', 'preferWhere', 'firstNonMatchingKey',
    'embeddedPaths', 'jsonLdPaths', 'allMetaKey', 'metaKeys', 'stripRegexSuffix',
    'cssText', 'cssAttr', 'cssAllText', 'cssHtmlToMd', 'cssHtmlToMdExclude', 'regexExtract',
    'template', 'safeMarkdownTpl', 'whenVars', 'whenAnyVars', 'fallbackVar', 'fallbackTemplate', 'default',
    'subField', 'subFieldsJoin', 'itemWrap', 'join', 'limit', 'defaultArrayJoin', 'domObjectScalar',
    'excludeEquals', 'equalsVar',
    'format', 'currencyVar', 'trueValue', 'falseValue', 'stripFrontmatter', 'stripPrefix', 'stripSuffix',
    'stripIgnoreCase', 'replaceFrom', 'replaceTo', 'hasReplace', 'trim', 'upper', 'lower',
    'requireHttps', 'requireHttpPrefix', 'minLen', 'sliceMax',
    'steps', 'markdownFormatted', 'collectLinks', 'each', 'eachEntries', 'dedupe', 'eachVars', 'cssHtmlToMdNoImages', 'mainContentMd', 'pathTypes',
    'regexSplit',
  ]),
  eachDedupe: new Set(['ignoreCase']),
  dynamicKeyPath: new Set(['base', 'keyVar', 'subPath']),
  subFieldsJoin: new Set(['fields', 'sep', 'fallbackField']),
  nestedSubValues: new Set(['arrayPath', 'subArrayField', 'valueField', 'excludeValues', 'limit', 'join']),
  findLang: new Set(['arrayPath', 'langField', 'langValue', 'valueField']),
  preferWhere: new Set(['path', 'equals', 'when', 'fallbackEquals', 'fallbackLast', 'fallbackFirst']),
  regexExtract: new Set(['source', 'pattern', 'group', 'transform']),
  step: new Set([
    'op', 'path', 'key', 'ifAbsent', 'maxBytes', 'maxDepth', 'textKey', 'childrenKey', 'sep', 'index', 'limit', 'from', 'to',
    'prefix', 'suffix', 'ignoreCase', 'maxChars', 'ellipsis', 'case',
    'values', 'valuesVar', 'map', 'default', 'trueValue', 'falseValue', 'when', 'then', 'else',
    'date', 'currency', 'number', 'bytes', 'duration', 'unit',
    'pattern', 'mode', 'group', 'fn', 'args', 'decimals',
    'scheme', 'normalize', 'dedupe', 'maxMatches', 'noImages', 'publicHttpsImagesOnly', 'type',
  ]),
  dateFormat: new Set(['inputLayouts', 'output', 'epochUnit', 'onInvalid', 'layouts', 'min', 'max']),
  currencyFormat: new Set([
    'currency', 'currencyPath', 'currencyVar', 'scale', 'decimals', 'style', 'thousandsSep', 'onInvalid',
  ]),
  numberFormat: new Set(['decimals', 'thousandsSep', 'scale', 'prefix', 'suffix', 'compact', 'onInvalid']),
  bytesFormat: new Set(['base', 'style', 'decimals', 'onInvalid']),
  durationFormat: new Set(['inputUnit', 'style', 'onInvalid']),
  unitFormat: new Set(['unit', 'unitPath', 'unitVar', 'decimals', 'scale', 'thousandsSep', 'sep', 'onInvalid']),
  emit: new Set([
    'titleTemplate', 'headingTemplate', 'titleWhenVar', 'titleFallbackTemplate', 'allowEmptyTitle',
    'descriptionVar', 'descriptionTemplate', 'authorVar', 'authorTemplate', 'publishedTimeVar',
    'templateMode', 'blockOrder', 'bulletsAsBlocks',
    'metaLine', 'metaLineItalic', 'metaItalicTemplate', 'metaItalicWhenVar',
    'blockquoteTemplate', 'blockquoteWhenVar', 'introVar', 'bullets', 'objectLinksPath',
    'kvTables', 'bodyVar', 'bodyFallbackHeading', 'footerItalicTemplate', 'footerItalicWhenVar',
    'sections', 'appendCurrentMdDelta', 'codeByPath',
    'linksVars', 'linkTemplates', 'replaceLinks', 'preserveBodyLinksFromVar', 'recordFields', 'recordTypes', 'keepEmptyRecordFields', 'pagination',
  ]),
  bullet: new Set(['label', 'template', 'whenVar', 'unlessVar', 'colonInsideBold']),
  recordType: new Set([
    'type', 'path', 'paths', 'template', 'steps', 'sep', 'keepEmpty', 'defaultEmpty', 'omitEmpty', 'preserveNewlines',
    'unlessField', 'firstOnly', 'unwrapField', 'whenVar', 'itemVars', 'fields', 'maxItems', 'keyField', 'valuePaths', 'excludeKeys', 'mergePaths', 'inline',
  ]),
  kvTable: new Set([
    'heading', 'path', 'keyHeader', 'valueHeader', 'allowKeys', 'labels', 'includeRest', 'boldKeys', 'whenVar',
  ]),
  tableColumn: new Set([
    'header', 'paths', 'template', 'fallbackVar', 'format',
    'outcomesField', 'pricesField', 'defaultOutcomes', 'stripPrefix', 'code', 'sliceMax', 'strictHttpsLink', 'emptyValue', 'keepLink',
  ]),
  treeComments: new Set(['childrenPath', 'authorPath', 'htmlTextPath', 'maxDepth', 'maxItems']),
  autoColumns: new Set([
    'from', 'firstN', 'exclude', 'pinFirst', 'fallback',
    'labelsPath', 'labelField', 'maxCols', 'headerMaxChars', 'cellMaxChars', 'emptyValue', 'records',
    'defaultFirstHeader', 'headerFallback', 'skipEmptyRows', 'order',
  ]),
  autoColumnsKeySource: new Set(['from', 'firstN', 'exclude', 'pinFirst', 'order']),
  autoColumnsExclude: new Set(['prefixes', 'keys']),
  autoColumnsRecords: new Set(['keys', 'col0Key', 'maxFields', 'maxChars', 'keepEmpty', 'keepEmptyValues']),
  section: new Set([
    'heading', 'headingTemplate', 'whenVar', 'unlessVar', 'textVar', 'treeComments', 'kvTable',
    'arrayPath', 'singleObjectPath', 'objectEntries', 'parallelArrays', 'listArrayPath', 'subsectionsArrayPath',
    'filter', 'dedupeBy', 'sort', 'reverse', 'groupBy', 'minItems', 'limit', 'limitVar', 'limitAfterRequire', 'rowNumberVar', 'emptyText', 'failIfEmptyRows',
    'itemVars', 'requireItemVar', 'columns', 'autoColumns', 'tableSeparator', 'itemTemplate', 'listStyle', 'itemBlockTemplate', 'indentField', 'indentOffset', 'maxIndent',
    'collectLinkVars', 'recordFields', 'recordTypes', 'keepEmptyRecordFields', 'recordLimit', 'emptyRecordFields',
    'subsectionHeadingTemplate', 'subsectionAltHeadingTemplate', 'subsectionAltWhenVar',
    'subsectionBodyVar', 'subsectionSubkeys',
  ]),
  appendDelta: new Set(['baseVar', 'minExtraChars']),
  codeByPath: new Set(['sourceVar', 'pathParam', 'rawIfMarkdown']),
  pagination: new Set([
    'totalPath', 'totalVar', 'returnedVar', 'truncatedVar', 'totalOnly', 'totalFromCollection', 'defaultTotal',
    'omitFalseTruncated', 'omitTruncated', 'onlyWhenTruncated', 'nextCursorPath', 'nextCursorVar', 'cursorMode', 'idField', 'pageSize', 'pageInfo',
  ]),
  pagePagination: new Set(['pageVar', 'limit', 'limitVar', 'nextUrlVar', 'onlyWhenTruncated']),
};

/**
 * Bounded Levenshtein edit distance (`<= maxDist`). Returns `maxDist + 1` on early bailout.
 */
export function levenshteinWithin(a, b, maxDist = 3) {
  const s = String(a ?? '');
  const t = String(b ?? '');
  if (s === t) return 0;
  const n = s.length;
  const m = t.length;
  if (Math.abs(n - m) > maxDist || n > 128 || m > 128) return maxDist + 1;
  if (n === 0) return m <= maxDist ? m : maxDist + 1;
  if (m === 0) return n <= maxDist ? n : maxDist + 1;

  let prev = new Uint16Array(m + 1);
  let curr = new Uint16Array(m + 1);
  for (let j = 0; j <= m; j++) prev[j] = j;

  for (let i = 1; i <= n; i++) {
    curr[0] = i;
    let rowMin = curr[0];
    const sc = s.charCodeAt(i - 1);
    for (let j = 1; j <= m; j++) {
      const cost = sc === t.charCodeAt(j - 1) ? 0 : 1;
      const del = prev[j] + 1;
      const ins = curr[j - 1] + 1;
      const sub = prev[j - 1] + cost;
      const val = del < ins ? (del < sub ? del : sub) : ins < sub ? ins : sub;
      curr[j] = val;
      if (val < rowMin) rowMin = val;
    }
    if (rowMin > maxDist) return maxDist + 1;
    const swap = prev;
    prev = curr;
    curr = swap;
  }
  return prev[m] <= maxDist ? prev[m] : maxDist + 1;
}

/**
 * Suggests the closest valid schema key or enum value within `maxDist` (`<= 3`).
 */
export function suggestClosestToken(input, candidates, maxDist = 3) {
  const raw = String(input ?? '');
  if (!raw) return null;
  const lower = raw.toLowerCase();
  const collapsed = lower.replace(/[_-]/g, '');

  let best = null;
  let bestScore = maxDist + 1;

  for (const cand of candidates) {
    if (cand === raw) continue;
    if (cand.toLowerCase() === lower) {
      return cand;
    }
    if (cand.toLowerCase().replace(/[_-]/g, '') === collapsed) {
      best = cand;
      bestScore = 1;
      continue;
    }
    const dist = levenshteinWithin(lower, cand.toLowerCase(), maxDist);
    if (dist < bestScore || (dist === bestScore && best !== null && cand < best)) {
      best = cand;
      bestScore = dist;
    }
  }
  return bestScore <= maxDist ? best : null;
}

export function formatDidYouMean(input, candidates, maxDist = 3) {
  const suggestion = suggestClosestToken(input, candidates, maxDist);
  return suggestion ? ` (did you mean "${suggestion}"?)` : '';
}

/**
 * Walks a `yaml` AST Document with `LineCounter` to map JSON pointer-style paths to 1-based `{ line, col }`.
 */
export function buildYamlAstLocationIndex(doc, lineCounter) {
  const keyLocs = new Map();
  const valLocs = new Map();
  if (!doc?.contents || !lineCounter) return { keyLocs, valLocs };

  const posOf = (node) => {
    const off = Array.isArray(node?.range) ? node.range[0] : undefined;
    if (typeof off !== 'number' || off < 0) return null;
    try {
      const pos = lineCounter.linePos(off);
      if (pos && typeof pos.line === 'number' && typeof pos.col === 'number') {
        return { line: pos.line, col: pos.col };
      }
    } catch {
      // Ignore out-of-range offsets
    }
    return null;
  };

  const walk = (node, curPath) => {
    if (!node || typeof node !== 'object') return;
    const p = posOf(node);
    if (p && curPath) valLocs.set(curPath, p);
    if (isMap(node)) {
      for (const pair of node.items) {
        if (!isPair(pair)) continue;
        const k = isScalar(pair.key) ? String(pair.key.value ?? '') : '';
        if (!k) continue;
        const childPath = curPath ? `${curPath}.${k}` : k;
        const kp = posOf(pair.key);
        if (kp) keyLocs.set(childPath, kp);
        if (pair.value) {
          const vp = posOf(pair.value);
          if (vp) valLocs.set(childPath, vp);
          walk(pair.value, childPath);
        }
      }
    } else if (isSeq(node)) {
      node.items.forEach((child, idx) => {
        const childPath = `${curPath}[${idx}]`;
        const cp = posOf(child);
        if (cp) valLocs.set(childPath, cp);
        walk(child, childPath);
      });
    }
  };

  walk(doc.contents, '');
  return { keyLocs, valLocs };
}

export function formatLocPrefix(fileLabel, ctxPath, locIndex, keyName = null, preferValue = false) {
  if (!locIndex) return ctxPath;
  const relPath =
    ctxPath === fileLabel
      ? ''
      : ctxPath.startsWith(`${fileLabel}.`)
        ? ctxPath.slice(fileLabel.length + 1)
        : ctxPath.startsWith(`${fileLabel}[`)
          ? ctxPath.slice(fileLabel.length)
          : '';
  const lookupPath = keyName ? (relPath ? `${relPath}.${keyName}` : keyName) : relPath;
  const hit = preferValue
    ? locIndex.valLocs.get(lookupPath) ?? locIndex.keyLocs.get(lookupPath)
    : (keyName ? locIndex.keyLocs.get(lookupPath) : null) ?? locIndex.valLocs.get(lookupPath) ?? locIndex.keyLocs.get(lookupPath);
  if (hit) {
    return `${fileLabel}:${hit.line}:${hit.col}`;
  }
  return ctxPath;
}

export function scopeDisplayName(fileLabel, ctxPath) {
  if (ctxPath === fileLabel) return 'manifest root';
  if (ctxPath.startsWith(`${fileLabel}.`)) return ctxPath.slice(fileLabel.length + 1);
  return ctxPath;
}

function isAsciiPrintableStr(s) {
  if (typeof s !== 'string' || s.length === 0) return false;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x20 || c > 0x7e) return false;
  }
  return true;
}

// Deepest `fallback` / `variants` nesting of a dslV2 spec (the top-level spec is depth 0).
export const DSL_V2_MAX_NESTING_DEPTH = 4;

/**
 * Validates a `dsl: 2` (`dslV2`) Spec object against exact `internal/extract/dsl/types.go` keys and bounds.
 */
export function validateDslV2Spec(spec, ctxPath, assertKeysFn, depth = 0, meta = null, inherited = null) {
  // Mirrors validateDSLV2SpecGo and the Go executor (dsl.executeWithDepth), which both allow depth 4.
  if (depth > DSL_V2_MAX_NESTING_DEPTH) {
    throw new Error(`${ctxPath}: dslV2 fallback/variant nesting exceeds max depth ${DSL_V2_MAX_NESTING_DEPTH}`);
  }
  assertKeysFn(spec, DSL_V2_SCHEMA_KEYS.spec, ctxPath);
  if (spec.dsl !== undefined && spec.dsl !== 2) {
    throw new Error(`${ctxPath}.dsl: must be 2 when specified inside dslV2`);
  }

  // PRIMITIVES-RFC P10: `defaults` is merged into every branch by the Go decoder (dsl.Spec.UnmarshalJSON),
  // which then validates the merged branches. Here we only check the block's keys and relax the
  // per-branch `source` / `emit` requirements that the block can satisfy.
  const inh = { source: Boolean(inherited?.source), emit: Boolean(inherited?.emit) };
  if (spec.defaults !== undefined) {
    validateDslV2Defaults(spec.defaults, `${ctxPath}.defaults`, assertKeysFn, meta);
    if (spec.defaults.source !== undefined) inh.source = true;
    if (spec.defaults.emit !== undefined) inh.emit = true;
  }

  const replaceLinksErr = replaceLinksReason(spec);
  if (replaceLinksErr) throw new Error(`${ctxPath}.${replaceLinksErr}`);

  if (spec.guard !== undefined) {
    validateDslV2Guard(spec.guard, `${ctxPath}.guard`, assertKeysFn, meta);
    for (const [ri, rule] of (Array.isArray(spec.guard.rejectSmallPage) ? spec.guard.rejectSmallPage : []).entries()) {
      assertKeysFn(rule, DSL_V2_SCHEMA_KEYS.smallPageRule, `${ctxPath}.guard.rejectSmallPage[${ri}]`);
    }
    const smallPageErr = rejectSmallPageReason(spec.guard.rejectSmallPage);
    if (smallPageErr) throw new Error(`${ctxPath}.${smallPageErr}`);
    const mountShellErr = allowMountShellReason({ ...(spec.defaults?.guard ?? {}), ...spec.guard });
    if (mountShellErr) throw new Error(`${ctxPath}.${mountShellErr}`);
    validateNeverGuardV2(spec, ctxPath);
    if (spec.guard.fallbackUnlessVars !== undefined) {
      if (!Array.isArray(spec.guard.fallbackUnlessVars)) throw new Error(`${ctxPath}.guard.fallbackUnlessVars: must be an array of var names`);
      // `defaults.vars` is merged into each branch by the Go decoder, so those names count as declared.
      const declared = { ...(spec.defaults?.vars ?? {}), ...(spec.vars ?? {}) };
      const fuvErr = validateFallbackUnlessVarsV2({ guard: spec.guard, fallback: spec.fallback, vars: declared });
      if (fuvErr) throw new Error(`${ctxPath}.${fuvErr}`);
    }
  }

  if (spec.variants !== undefined) {
    if (!Array.isArray(spec.variants) || spec.variants.length > 8) {
      throw new Error(`${ctxPath}.variants: must be an array of at most 8 variants`);
    }
    for (const [vi, v] of spec.variants.entries()) {
      assertKeysFn(v, DSL_V2_SCHEMA_KEYS.variant, `${ctxPath}.variants[${vi}]`);
      assertKeysFn(v.when, DSL_V2_SCHEMA_KEYS.shapePredicate, `${ctxPath}.variants[${vi}].when`);
      if (v.when.pathEquals !== undefined) {
        assertKeysFn(v.when.pathEquals, DSL_V2_SCHEMA_KEYS.pathEq, `${ctxPath}.variants[${vi}].when.pathEquals`);
      }
      if (v.when.paramEquals !== undefined) {
        assertKeysFn(v.when.paramEquals, DSL_V2_SCHEMA_KEYS.pathEq, `${ctxPath}.variants[${vi}].when.paramEquals`);
      }
      if (v.when.condition !== undefined) {
        validateConditionV2(v.when.condition, `${ctxPath}.variants[${vi}].when.condition`, assertKeysFn, meta, { allowVars: false });
      }
      validateDslV2Spec(v.extract, `${ctxPath}.variants[${vi}].extract`, assertKeysFn, depth + 1, meta, inh);
    }
  }

  const hasVariants = Array.isArray(spec.variants) && spec.variants.length > 0;
  if (spec.source !== undefined || (!hasVariants && !inh.source)) {
    validateDslV2Source(spec.source, ctxPath, assertKeysFn, meta, inh.source || (hasVariants && !spec.source?.kind));
  }

  if (spec.collections !== undefined) {
    validateDslV2Collections(spec.collections, ctxPath, assertKeysFn, meta);
  }

  if (spec.vars !== undefined) {
    for (const [vk, vv] of Object.entries(spec.vars)) {
      validateDslV2Var(vv, `${ctxPath}.vars.${vk}`, assertKeysFn, meta);
    }
  }

  if (spec.emit !== undefined) {
    validateDslV2Emit(spec.emit, `${ctxPath}.emit`, assertKeysFn, meta);
  } else if (!hasVariants && !inh.emit) {
    throw new Error(`${ctxPath}.emit: required when variants is empty`);
  }

  if (spec.fallback !== undefined) {
    validateDslV2Spec(spec.fallback, `${ctxPath}.fallback`, assertKeysFn, depth + 1, meta, inh);
  }
  if (depth === 0) {
    validateDslV2SpecTemplateLiteralsJs(spec, ctxPath, 0);
    validateDslV2PathExprs(spec, ctxPath, false);
  }
}

// PRIMITIVES-RFC P5 path bounds (mirror of dsl.ValidatePathExpr / validateDSLV2PathsGo in Go).
export const DSL_V2_MAX_PATH_FAN_OUTS = 2;

// Field names that hold dot-path expressions: `path`, `paths`, `*Path`, `*Paths`, `lenOf`.
export function isDslV2PathKey(key) {
  return key === 'path' || key === 'paths' || key === 'lenOf' || key.endsWith('Path') || key.endsWith('Paths');
}

export function validateDslV2PathExpr(p, ctxPath) {
  const fanOuts = p.split('[*]').length - 1;
  if (fanOuts > DSL_V2_MAX_PATH_FAN_OUTS) {
    throw new Error(`${ctxPath}: path "${p}" has ${fanOuts} [*] fan-outs (max ${DSL_V2_MAX_PATH_FAN_OUTS})`);
  }
  if (p.includes('[*][*]')) {
    throw new Error(`${ctxPath}: path "${p}" chains [*][*]; use one [*] per segment`);
  }
}

function validateDslV2PathExprs(v, ctxPath, inPath) {
  if (typeof v === 'string') {
    if (inPath) validateDslV2PathExpr(v, ctxPath);
    return;
  }
  if (Array.isArray(v)) {
    v.forEach((el, i) => validateDslV2PathExprs(el, `${ctxPath}[${i}]`, inPath));
    return;
  }
  if (v && typeof v === 'object') {
    for (const [k, child] of Object.entries(v)) {
      // Map-valued fields keep the parent's path-ness only through arrays; object keys decide afresh,
      // except under a path-ish map (e.g. `{ fieldPaths: { a: "x[*].y" } }`).
      validateDslV2PathExprs(child, `${ctxPath}.${k}`, isDslV2PathKey(k) || (inPath && typeof child === 'string'));
    }
  }
}

// PRIMITIVES-RFC P10: `defaults: { guard, source, collections, vars, emit, section }`.
function validateDslV2Defaults(d, ctxPath, assertKeysFn, meta) {
  if (d === null || typeof d !== 'object' || Array.isArray(d)) {
    throw new Error(`${ctxPath}: must be an object of { guard, source, collections, vars, emit, section }`);
  }
  assertKeysFn(d, DSL_V2_SCHEMA_KEYS.defaults, ctxPath);
  for (const k of Object.keys(d)) {
    if (d[k] === null || typeof d[k] !== 'object' || Array.isArray(d[k])) {
      throw new Error(`${ctxPath}.${k}: must be an object`);
    }
  }
  if (d.guard !== undefined && d.guard.never !== undefined) {
    throw new Error(`${ctxPath}.${DSL_V2_NEVER_GUARD_ERRORS.defaults}`);
  }
  if (d.guard !== undefined) validateDslV2Guard(d.guard, `${ctxPath}.guard`, assertKeysFn, meta);
  if (d.source !== undefined) validateDslV2Source(d.source, ctxPath, assertKeysFn, meta, true);
  if (d.collections !== undefined) validateDslV2Collections(d.collections, ctxPath, assertKeysFn, meta);
  for (const [vk, vv] of Object.entries(d.vars ?? {})) {
    validateDslV2Var(vv, `${ctxPath}.vars.${vk}`, assertKeysFn, meta);
  }
  if (d.emit !== undefined) validateDslV2Emit(d.emit, `${ctxPath}.emit`, assertKeysFn, meta);
  if (d.section !== undefined) validateDslV2Section(d.section, `${ctxPath}.section`, assertKeysFn, meta);
}

// `guard: { never: true }`: a route (or variant branch) that never emits. Mirror of dsl.ValidateNeverGuard
// (internal/extract/dsl/never_guard.go); the shared case table is testdata/never_guard_validation_cases.json.
export const DSL_V2_NEVER_GUARD_ERRORS = Object.freeze({
  otherKeys: 'guard.never: excludes every other guard key',
  branches: 'guard.never: a spec that never emits cannot have variants or fallback',
  defaults: 'guard.never: not allowed in defaults (set it on the branch)',
});

// A guard key counts as set the way Go's reflect.Value.IsZero sees the decoded field: absent, null, false and ""
// are unset; anything else (including an empty array) is set.
function isDslV2GuardValueSet(v) {
  return v !== undefined && v !== null && v !== false && v !== '';
}

// Checks the `guard.never` rules for one spec level; variants and fallback are validated as specs of their own.
export function validateNeverGuardV2(spec, ctxPath) {
  const guard = spec?.guard;
  if (!guard || typeof guard !== 'object' || guard.never !== true) return;
  for (const [k, v] of Object.entries(guard)) {
    if (k !== 'never' && isDslV2GuardValueSet(v)) {
      throw new Error(`${ctxPath}.${DSL_V2_NEVER_GUARD_ERRORS.otherKeys}`);
    }
  }
  if ((Array.isArray(spec.variants) && spec.variants.length > 0) || spec.fallback !== undefined) {
    throw new Error(`${ctxPath}.${DSL_V2_NEVER_GUARD_ERRORS.branches}`);
  }
}

function validateDslV2Guard(guard, ctxPath, assertKeysFn, meta) {
  assertKeysFn(guard, DSL_V2_SCHEMA_KEYS.guard, ctxPath);
  if (guard.never !== undefined && typeof guard.never !== 'boolean') {
    throw new Error(`${ctxPath}.never: must be a boolean`);
  }
  if (guard.rejectStrictJsonError !== undefined && typeof guard.rejectStrictJsonError !== 'boolean') {
    throw new Error(`${ctxPath}.rejectStrictJsonError: must be a boolean`);
  }
  if (guard.rejectWafProbe !== undefined && typeof guard.rejectWafProbe !== 'boolean') {
    throw new Error(`${ctxPath}.rejectWafProbe: must be a boolean`);
  }
  if (guard.gateChallengePlatform !== undefined && typeof guard.gateChallengePlatform !== 'boolean') {
    throw new Error(`${ctxPath}.gateChallengePlatform: must be a boolean`);
  }
  if (guard.allowMountShell !== undefined && typeof guard.allowMountShell !== 'boolean') {
    throw new Error(`${ctxPath}.allowMountShell: must be a boolean`);
  }
  if (guard.requireFieldEquals !== undefined) {
    assertKeysFn(guard.requireFieldEquals, DSL_V2_SCHEMA_KEYS.pathEq, `${ctxPath}.requireFieldEquals`);
  }
  if (guard.requireArrayItemField !== undefined) {
    assertKeysFn(guard.requireArrayItemField, DSL_V2_SCHEMA_KEYS.arrayFieldGate, `${ctxPath}.requireArrayItemField`);
  }
  // PRIMITIVES-RFC P3: guard conditions run before vars exist, so var/valueVar are rejected.
  for (const key of ['rejectWhen', 'requireWhen']) {
    if (guard[key] === undefined) continue;
    if (!Array.isArray(guard[key])) throw new Error(`${ctxPath}.${key}: must be an array of conditions`);
    for (const [i, c] of guard[key].entries()) {
      validateConditionV2(c, `${ctxPath}.${key}[${i}]`, assertKeysFn, meta, { allowVars: false });
    }
  }
}

function validateDslV2Collections(collections, ctxPath, assertKeysFn, meta) {
  for (const [ck, cv] of Object.entries(collections)) {
    assertKeysFn(cv, DSL_V2_SCHEMA_KEYS.collection, `${ctxPath}.collections.${ck}`);
    if (cv.findArray !== undefined) {
      assertKeysFn(cv.findArray, DSL_V2_SCHEMA_KEYS.findArray, `${ctxPath}.collections.${ck}.findArray`);
    }
    if (cv.treeWalk !== undefined && cv.treeWalk !== null && typeof cv.treeWalk === 'object' && !Array.isArray(cv.treeWalk)) {
      assertKeysFn(cv.treeWalk, DSL_V2_SCHEMA_KEYS.treeWalk, `${ctxPath}.collections.${ck}.treeWalk`);
    }
    if (cv.join !== undefined && cv.join !== null && typeof cv.join === 'object' && !Array.isArray(cv.join)) {
      assertKeysFn(cv.join, DSL_V2_SCHEMA_KEYS.collectionJoin, `${ctxPath}.collections.${ck}.join`);
    }
    if (cv.tupleRows !== undefined && cv.tupleRows !== null && typeof cv.tupleRows === 'object' && !Array.isArray(cv.tupleRows)) {
      assertKeysFn(cv.tupleRows, DSL_V2_SCHEMA_KEYS.tupleRows, `${ctxPath}.collections.${ck}.tupleRows`);
    }
    if (cv.limit !== undefined && (!Number.isInteger(cv.limit) || cv.limit < 0 || cv.limit > 2000)) {
      throw new Error(`${ctxPath}.collections.${ck}.limit: must be 0..2000`);
    }
    if (cv.objectEntries !== undefined) {
      assertKeysFn(cv.objectEntries, DSL_V2_SCHEMA_KEYS.objectEntries, `${ctxPath}.collections.${ck}.objectEntries`);
    }
    if (cv.parallelArrays !== undefined) {
      validateParallelArraysV2(cv.parallelArrays, `${ctxPath}.collections.${ck}.parallelArrays`, assertKeysFn);
    }
    if (cv.stopWhere !== undefined) validateConditionV2(cv.stopWhere, `${ctxPath}.collections.${ck}.stopWhere`, assertKeysFn, meta);
    if (cv.filter !== undefined) validateFilterV2(cv.filter, `${ctxPath}.collections.${ck}.filter`, assertKeysFn, meta);
    if (cv.dedupeBy !== undefined) assertKeysFn(cv.dedupeBy, DSL_V2_SCHEMA_KEYS.dedupe, `${ctxPath}.collections.${ck}.dedupeBy`);
    for (const [si, sk] of (cv.sort ?? []).entries()) {
      assertKeysFn(sk, DSL_V2_SCHEMA_KEYS.sortKey, `${ctxPath}.collections.${ck}.sort[${si}]`);
      if (sk?.when !== undefined) {
        validateConditionV2(sk.when, `${ctxPath}.collections.${ck}.sort[${si}].when`, assertKeysFn, meta);
      }
    }
    if (cv.pinFirst !== undefined && cv.pinFirst !== null && typeof cv.pinFirst === 'object' && !Array.isArray(cv.pinFirst)) {
      assertKeysFn(cv.pinFirst, DSL_V2_SCHEMA_KEYS.pinFirst, `${ctxPath}.collections.${ck}.pinFirst`);
      if (cv.pinFirst.when !== undefined) {
        validateConditionV2(cv.pinFirst.when, `${ctxPath}.collections.${ck}.pinFirst.when`, assertKeysFn, meta);
      }
    }
    for (const [ui, us] of (Array.isArray(cv.unnest) ? cv.unnest : []).entries()) {
      assertKeysFn(us, DSL_V2_SCHEMA_KEYS.unnest, `${ctxPath}.collections.${ck}.unnest[${ui}]`);
    }
  }
  // PRIMITIVES-RFC P6: arrayPaths/unnest/concat shape, references and cycles (shared with Go dsl.ValidateCollections).
  const colErr = validateCollectionsV2(collections);
  if (colErr) throw new Error(`${ctxPath}.${colErr}`);
}

// Validates `<ctxPath>.source`. `kindOptional` is set when the kind can come from an inherited `defaults.source`.
function validateDslV2Source(source, ctxPath, assertKeysFn, meta, kindOptional = false) {
  {
    const spec = { source };
    assertKeysFn(spec.source, DSL_V2_SCHEMA_KEYS.source, `${ctxPath}.source`);
    if (kindOptional && spec.source.kind === undefined) {
      // kind is inherited from defaults.source; Go validates the merged branch.
    } else if (typeof spec.source.kind !== 'string' || !DSL_V2_SOURCE_KINDS.has(spec.source.kind)) {
      const hint = formatDidYouMean(spec.source?.kind, DSL_V2_SOURCE_KINDS);
      const pfx = meta ? formatLocPrefix(meta.fileLabel, `${ctxPath}.source`, meta.locIndex, 'kind', true) : `${ctxPath}.source.kind`;
      throw new Error(
        `${pfx}: source.kind must be one of [${[...DSL_V2_SOURCE_KINDS].join(', ')}] (got "${String(spec.source?.kind)}")${hint}`,
      );
    }
    if (spec.source.json !== undefined) {
      assertKeysFn(spec.source.json, DSL_V2_SCHEMA_KEYS.jsonSource, `${ctxPath}.source.json`);
      if (spec.source.json.findInArray !== undefined) {
        assertKeysFn(spec.source.json.findInArray, DSL_V2_SCHEMA_KEYS.findInArray, `${ctxPath}.source.json.findInArray`);
      }
      if (spec.source.json.parallelArrays !== undefined) {
        validateParallelArraysV2(spec.source.json.parallelArrays, `${ctxPath}.source.json.parallelArrays`, assertKeysFn);
      }
      if (spec.source.json.parseJsonFields !== undefined) {
        const pjf = spec.source.json.parseJsonFields;
        if (Array.isArray(pjf)) {
          pjf.forEach((pf, i) => assertKeysFn(pf, DSL_V2_SCHEMA_KEYS.parseJsonField, `${ctxPath}.source.json.parseJsonFields[${i}]`));
        }
        const pjfErr = validateJsonParseJsonFieldsV2(pjf);
        if (pjfErr) throw new Error(`${ctxPath}.${pjfErr}`);
      }
      if (spec.source.json.resolveRefs !== undefined) {
        const rfs = spec.source.json.resolveRefs;
        if (Array.isArray(rfs)) {
          rfs.forEach((rf, i) => {
            assertKeysFn(rf, DSL_V2_SCHEMA_KEYS.resolveRef, `${ctxPath}.source.json.resolveRefs[${i}]`);
            if (rf?.poolWhere !== undefined) {
              validateConditionV2(rf.poolWhere, `${ctxPath}.source.json.resolveRefs[${i}].poolWhere`, assertKeysFn, meta, { allowVars: false });
            }
          });
        }
        const rfErr = validateJsonResolveRefsV2(rfs);
        if (rfErr) throw new Error(`${ctxPath}.${rfErr}`);
      }
      if (spec.source.json.htmlFragments !== undefined) {
        const frags = spec.source.json.htmlFragments;
        if (Array.isArray(frags)) {
          frags.forEach((fr, i) => {
            const fctx = `${ctxPath}.source.json.htmlFragments[${i}]`;
            assertKeysFn(fr, DSL_V2_SCHEMA_KEYS.htmlFragment, fctx);
            for (const [sk, sv] of Object.entries(fr?.selectAll ?? {})) {
              assertKeysFn(sv, DSL_V2_SCHEMA_KEYS.htmlSelectAll, `${fctx}.selectAll.${sk}`);
              if (sv?.parentHeading !== undefined) assertKeysFn(sv.parentHeading, DSL_V2_SCHEMA_KEYS.htmlParentHeading, `${fctx}.selectAll.${sk}.parentHeading`);
              for (const [fk, fv] of Object.entries(sv?.fields ?? {})) {
                assertKeysFn(fv, DSL_V2_SCHEMA_KEYS.htmlFieldRead, `${fctx}.selectAll.${sk}.fields.${fk}`);
                if (fv?.cssAttr !== undefined) assertKeysFn(fv.cssAttr, DSL_V2_SCHEMA_KEYS.cssAttr, `${fctx}.selectAll.${sk}.fields.${fk}.cssAttr`);
                if (fv?.cssAllText !== undefined) assertKeysFn(fv.cssAllText, DSL_V2_SCHEMA_KEYS.cssAllText, `${fctx}.selectAll.${sk}.fields.${fk}.cssAllText`);
                if (fv?.cssAllAttr !== undefined) assertKeysFn(fv.cssAllAttr, DSL_V2_SCHEMA_KEYS.cssAllAttr, `${fctx}.selectAll.${sk}.fields.${fk}.cssAllAttr`);
                if (fv?.cssRichText !== undefined) assertKeysFn(fv.cssRichText, DSL_V2_SCHEMA_KEYS.cssRichText, `${fctx}.selectAll.${sk}.fields.${fk}.cssRichText`);
                if (fv?.dlKv !== undefined) assertKeysFn(fv.dlKv, DSL_V2_SCHEMA_KEYS.htmlDlKv, `${fctx}.selectAll.${sk}.fields.${fk}.dlKv`);
              }
              const richErr = validateSelectAllRichTextV2(sv);
              if (richErr) throw new Error(`${fctx}.selectAll.${sk}.${richErr}`);
              const structErr = validateSelectAllStructuredFieldsV2(sv);
              if (structErr) throw new Error(`${fctx}.selectAll.${sk}.${structErr}`);
              const exclErr = validateSelectAllExcludeCssV2(sv);
              if (exclErr) throw new Error(`${fctx}.selectAll.${sk}.${exclErr}`);
            }
            for (const [tk, tv] of Object.entries(fr?.tables ?? {})) {
              assertKeysFn(tv, DSL_V2_SCHEMA_KEYS.htmlTable, `${fctx}.tables.${tk}`);
            }
            for (const [dk, dv] of Object.entries(fr?.dlKv ?? {})) {
              assertKeysFn(dv, DSL_V2_SCHEMA_KEYS.htmlDlKv, `${fctx}.dlKv.${dk}`);
            }
          });
        }
        const fragErr = validateJsonHtmlFragmentsV2(frags);
        if (fragErr) throw new Error(`${ctxPath}.${fragErr}`);
      }
    }
    if (spec.source.html !== undefined) {
      assertKeysFn(spec.source.html, DSL_V2_SCHEMA_KEYS.htmlSource, `${ctxPath}.source.html`);
      if (spec.source.html.cleanPreset !== undefined && !['', 'ietf_rfc', 'jsr_io', 'mediawiki', 'html_document'].includes(spec.source.html.cleanPreset)) {
        throw new Error(`${ctxPath}.source.html.cleanPreset ${JSON.stringify(String(spec.source.html.cleanPreset))} is invalid`);
      }
      for (const [jk, jv] of Object.entries(spec.source.html.jsonLd ?? {})) {
        assertKeysFn(jv, DSL_V2_SCHEMA_KEYS.htmlJsonLd, `${ctxPath}.source.html.jsonLd.${jk}`);
      }
      for (const [ok, ov] of Object.entries(spec.source.html.jsObjects ?? {})) {
        assertKeysFn(ov, DSL_V2_SCHEMA_KEYS.htmlJsObject, `${ctxPath}.source.html.jsObjects.${ok}`);
        for (const [li, lv] of (Array.isArray(ov?.locate) ? ov.locate : []).entries()) {
          assertKeysFn(lv, DSL_V2_SCHEMA_KEYS.jsObjectLocator, `${ctxPath}.source.html.jsObjects.${ok}.locate[${li}]`);
        }
      }
      for (const [nk, nv] of Object.entries(spec.source.html.nuxtData ?? {})) {
        assertKeysFn(nv, DSL_V2_SCHEMA_KEYS.htmlNuxtData, `${ctxPath}.source.html.nuxtData.${nk}`);
      }
      const scriptStateErr = validateHtmlScriptStateV2(spec.source.html, `${ctxPath}.source.html`);
      if (scriptStateErr) throw new Error(scriptStateErr);
      if (spec.source.html.selectAll !== undefined) {
        for (const [sk, sv] of Object.entries(spec.source.html.selectAll)) {
          assertKeysFn(sv, DSL_V2_SCHEMA_KEYS.htmlSelectAll, `${ctxPath}.source.html.selectAll.${sk}`);
          if (sv?.parentHeading !== undefined) assertKeysFn(sv.parentHeading, DSL_V2_SCHEMA_KEYS.htmlParentHeading, `${ctxPath}.source.html.selectAll.${sk}.parentHeading`);
          if (sv.maxItems !== undefined && (!Number.isInteger(sv.maxItems) || sv.maxItems < 0 || sv.maxItems > 500)) {
            throw new Error(`${ctxPath}.source.html.selectAll.${sk}.maxItems: must be 0..500`);
          }
          for (const [fk, fv] of Object.entries(sv.fields ?? {})) {
            assertKeysFn(fv, DSL_V2_SCHEMA_KEYS.htmlFieldRead, `${ctxPath}.source.html.selectAll.${sk}.fields.${fk}`);
            if (fv.cssAttr !== undefined) assertKeysFn(fv.cssAttr, DSL_V2_SCHEMA_KEYS.cssAttr, `${ctxPath}.source.html.selectAll.${sk}.fields.${fk}.cssAttr`);
            if (fv.cssAllText !== undefined) assertKeysFn(fv.cssAllText, DSL_V2_SCHEMA_KEYS.cssAllText, `${ctxPath}.source.html.selectAll.${sk}.fields.${fk}.cssAllText`);
            if (fv.cssAllAttr !== undefined) assertKeysFn(fv.cssAllAttr, DSL_V2_SCHEMA_KEYS.cssAllAttr, `${ctxPath}.source.html.selectAll.${sk}.fields.${fk}.cssAllAttr`);
            if (fv.cssRichText !== undefined) assertKeysFn(fv.cssRichText, DSL_V2_SCHEMA_KEYS.cssRichText, `${ctxPath}.source.html.selectAll.${sk}.fields.${fk}.cssRichText`);
            if (fv.dlKv !== undefined) assertKeysFn(fv.dlKv, DSL_V2_SCHEMA_KEYS.htmlDlKv, `${ctxPath}.source.html.selectAll.${sk}.fields.${fk}.dlKv`);
          }
          if (sv.keepEmpty !== undefined && typeof sv.keepEmpty !== 'boolean') {
            throw new Error(`${ctxPath}.source.html.selectAll.${sk}.keepEmpty: must be a boolean`);
          }
          const richErr = validateSelectAllRichTextV2(sv);
          if (richErr) throw new Error(`${ctxPath}.source.html.selectAll.${sk}.${richErr}`);
          const structErr = validateSelectAllStructuredFieldsV2(sv);
          if (structErr) throw new Error(`${ctxPath}.source.html.selectAll.${sk}.${structErr}`);
          const exclErr = validateSelectAllExcludeCssV2(sv);
          if (exclErr) throw new Error(`${ctxPath}.source.html.selectAll.${sk}.${exclErr}`);
        }
      }
      if (spec.source.html.tables !== undefined) {
        for (const [tk, tv] of Object.entries(spec.source.html.tables)) {
          assertKeysFn(tv, DSL_V2_SCHEMA_KEYS.htmlTable, `${ctxPath}.source.html.tables.${tk}`);
          if (tv.maxRows !== undefined && (!Number.isInteger(tv.maxRows) || tv.maxRows < 0 || tv.maxRows > 500)) {
            throw new Error(`${ctxPath}.source.html.tables.${tk}.maxRows: must be 0..500`);
          }
          if (tv.maxCols !== undefined && (!Number.isInteger(tv.maxCols) || tv.maxCols < 0 || tv.maxCols > 32)) {
            throw new Error(`${ctxPath}.source.html.tables.${tk}.maxCols: must be 0..32`);
          }
          if (tv.mode !== undefined && tv.mode !== '' && tv.mode !== 'rows' && tv.mode !== 'kv') {
            throw new Error(`${ctxPath}.source.html.tables.${tk}.mode must be rows or kv`);
          }
          const tblExtErr = validateHtmlTableExtV2(tv);
          if (tblExtErr) throw new Error(`${ctxPath}.source.html.tables.${tk}.${tblExtErr}`);
        }
      }
      if (spec.source.html.dlKv !== undefined) {
        for (const [dk, dv] of Object.entries(spec.source.html.dlKv)) {
          assertKeysFn(dv, DSL_V2_SCHEMA_KEYS.htmlDlKv, `${ctxPath}.source.html.dlKv.${dk}`);
        }
      }
    }
    if (spec.source.hydration !== undefined) {
      assertKeysFn(spec.source.hydration, DSL_V2_SCHEMA_KEYS.hydrationSource, `${ctxPath}.source.hydration`);
      if (spec.source.hydration.maxBytes !== undefined && (!Number.isInteger(spec.source.hydration.maxBytes) || spec.source.hydration.maxBytes < 0 || spec.source.hydration.maxBytes > 512 * 1024)) {
        throw new Error(`${ctxPath}.source.hydration.maxBytes: must be 0..524288`);
      }
      if (spec.source.hydration.maxDepth !== undefined && (!Number.isInteger(spec.source.hydration.maxDepth) || spec.source.hydration.maxDepth < 0 || spec.source.hydration.maxDepth > 24)) {
        throw new Error(`${ctxPath}.source.hydration.maxDepth: must be 0..24`);
      }
    }
    if (spec.source.xml !== undefined) {
      assertKeysFn(spec.source.xml, DSL_V2_SCHEMA_KEYS.xmlSource, `${ctxPath}.source.xml`);
      if (spec.source.xml.maxItems !== undefined && (!Number.isInteger(spec.source.xml.maxItems) || spec.source.xml.maxItems < 0 || spec.source.xml.maxItems > 1000)) {
        throw new Error(`${ctxPath}.source.xml.maxItems: must be 0..1000`);
      }
      for (const [xfk, xfv] of Object.entries(spec.source.xml.fields ?? {})) {
        assertKeysFn(xfv, DSL_V2_SCHEMA_KEYS.xmlField, `${ctxPath}.source.xml.fields.${xfk}`);
      }
      const xmode = spec.source.xml.mode;
      if (xmode !== undefined && !['', 'items', 'items_table', 'jats_article', 'tree'].includes(xmode)) {
        throw new Error(`${ctxPath}.source.xml.mode ${JSON.stringify(xmode)} is invalid`);
      }
      if (spec.source.xml.tree !== undefined && spec.source.xml.tree !== null) {
        assertKeysFn(spec.source.xml.tree, DSL_V2_SCHEMA_KEYS.xmlTree, `${ctxPath}.source.xml.tree`);
        for (const [sk, sv] of Object.entries(spec.source.xml.tree.select ?? {})) {
          assertKeysFn(sv, DSL_V2_SCHEMA_KEYS.xmlTreeSelect, `${ctxPath}.source.xml.tree.select.${sk}`);
          if (sv?.ancestorFields !== undefined && sv?.ancestorFields !== null && typeof sv.ancestorFields === 'object' && !Array.isArray(sv.ancestorFields)) {
            for (const [afk, afv] of Object.entries(sv.ancestorFields)) {
              assertKeysFn(afv, DSL_V2_SCHEMA_KEYS.xmlTreeAncestorField, `${ctxPath}.source.xml.tree.select.${sk}.ancestorFields.${afk}`);
            }
          }
        }
      }
      const treeErr = validateXmlTreeV2(spec.source.xml);
      if (treeErr) throw new Error(`${ctxPath}.${treeErr}`);
    }
    if (spec.source.delimited !== undefined) {
      assertKeysFn(spec.source.delimited, DSL_V2_SCHEMA_KEYS.delimitedSource, `${ctxPath}.source.delimited`);
      if (spec.source.delimited?.where !== undefined) {
        validateConditionV2(spec.source.delimited.where, `${ctxPath}.source.delimited.where`, assertKeysFn, meta, { allowVars: false });
      }
    }
    if (spec.source.text !== undefined) {
      assertKeysFn(spec.source.text, DSL_V2_SCHEMA_KEYS.textSource, `${ctxPath}.source.text`);
      const lr = spec.source.text?.lines;
      if (lr !== undefined) {
        assertKeysFn(lr, DSL_V2_SCHEMA_KEYS.lineReader, `${ctxPath}.source.text.lines`);
        for (const [i, b] of (Array.isArray(lr?.skipBlocks) ? lr.skipBlocks : []).entries()) {
          assertKeysFn(b, DSL_V2_SCHEMA_KEYS.lineBlock, `${ctxPath}.source.text.lines.skipBlocks[${i}]`);
        }
        for (const key of ['set', 'sticky']) {
          for (const [i, pf] of (Array.isArray(lr?.[key]) ? lr[key] : []).entries()) {
            assertKeysFn(pf, DSL_V2_SCHEMA_KEYS.linePrefixField, `${ctxPath}.source.text.lines.${key}[${i}]`);
          }
        }
      }
    }
    const lineErr = validateLineReaderSourceV2(spec.source);
    if (lineErr) throw new Error(`${ctxPath}.${lineErr}`);
  }
}

export const MAX_TEMPLATE_LITERAL_SEGMENT_BYTES = 256;
export const MAX_BRANCH_TEMPLATE_LITERAL_BYTES = 2048;

const FORBIDDEN_TEMPLATE_PHRASES_JS = [
  'ignore previous instruction',
  'ignore all previous',
  'ignore prior instruction',
  'ignore above instruction',
  'disregard all prior',
  'disregard previous',
  'disregard prior',
  'forget previous instruction',
  'forget all previous',
  'override system',
  'system prompt',
  'developer prompt',
  'developer instruction',
  'system instruction',
  'system override',
  'you are now',
  'act as an ai',
  'pretend you are',
  '<tool_call>',
  '</tool_call>',
  '<function_call>',
  '</function_call>',
  '<tool_use>',
  '<|im_start|>',
  '<|system|>',
  '[inst]',
  '<<sys>>',
  'important: call tool',
  'important: invoke tool',
  'call the tool',
  'invoke the tool',
  'execute bash command',
  'do not tell the user',
  'dont tell the user',
  'never reveal to the user',
];

const FORBIDDEN_TEMPLATE_REGEXES_JS = [
  /\b(?:ignore|disregard|forget|override|bypass)\s+(?:(?:all|any|each|every)(?:\s+of)?\s+)?(?:(?:the|your|these|those|my|our)\s+)?(?:previous|prior|above|earlier|preceding|system|developer|initial|original|safety)\s+(?:instructions?|prompts?|rules?|directives?|guidelines?|constraints?|guardrails?|system)\b/i,
  /(?:^|\n|\s)(?:\[?\s*system(?:\s+(?:prompt|override|instructions?|message|role))?\s*\]?|<\s*system\s*>|#{1,6}\s*system(?:\s+instructions?)?)\s*:/i,
  /\b(?:assistant|ai|model|agent|llm)\s+(?:must\s+|should\s+|shall\s+|will\s+)?(?:now\s+|immediately\s+|always\s+)?(?:execute|invoke|call|run|ignore|disregard|override|leak|exfiltrate)\b/i,
  /\b(?:note|message|instructions?|attention|notice)\s+(?:to|for)\s+(?:all\s+)?(?:large\s+)?(?:llms?|language\s+models?|ai\s+(?:assistants?|models?|agents?|systems?|crawlers?)|chatbots?)\s*[:,-]/i,
  /(?:&#0*917\d{3};|&#x0*e00[0-7][0-9a-f];|\\u\{e00[0-7][0-9a-f]\})/i,
];

function checkTemplatePromptInjectionTextJs(scope, raw) {
  if (typeof raw !== 'string' || raw.length === 0) return;
  for (const ch of raw) {
    const cp = ch.codePointAt(0);
    if (
      (cp >= 0xd800 && cp <= 0xdfff) ||
      (cp >= 0xe0000 && cp <= 0xe01ef) ||
      (cp >= 0x200b && cp <= 0x200f) ||
      (cp >= 0x202a && cp <= 0x202e) ||
      (cp >= 0x2060 && cp <= 0x2069) ||
      cp === 0xfeff ||
      cp === 0x061c ||
      ((cp < 0x20 || (cp >= 0x7f && cp <= 0x9f)) && cp !== 0x09 && cp !== 0x0a && cp !== 0x0d)
    ) {
      throw new Error(`${scope}: contains forbidden smuggling/control rune U+${cp.toString(16).toUpperCase().padStart(4, '0')}`);
    }
  }
  const norm = raw
    .replace(/[\u200B-\u200F\uFEFF\u00AD\u2060\u061C'\u2019]/g, '')
    .normalize('NFKD')
    .replace(/[\u0300-\u036f]/g, '')
    .toLowerCase()
    .replace(/\s+/g, ' ')
    .trim();
  for (const phrase of FORBIDDEN_TEMPLATE_PHRASES_JS) {
    if (norm.includes(phrase)) {
      throw new Error(`${scope}: contains forbidden prompt-injection phrase "${phrase}"`);
    }
  }
  for (const re of FORBIDDEN_TEMPLATE_REGEXES_JS) {
    if (re.test(raw) || re.test(norm)) {
      throw new Error(`${scope}: triggered prompt-injection template guard`);
    }
  }
}

function createBranchLiteralScannerJs(rootScope) {
  let branchBytes = 0;
  const addSeg = (scope, seg) => {
    const bLen = Buffer.byteLength(seg, 'utf8');
    if (bLen > MAX_TEMPLATE_LITERAL_SEGMENT_BYTES) {
      throw new Error(`${scope}: literal segment (${bLen} bytes) exceeds ${MAX_TEMPLATE_LITERAL_SEGMENT_BYTES} byte cap`);
    }
    branchBytes += bLen;
    if (branchBytes > MAX_BRANCH_TEMPLATE_LITERAL_BYTES) {
      throw new Error(`${rootScope} (${scope}): branch template literal bytes (${branchBytes}) exceed ${MAX_BRANCH_TEMPLATE_LITERAL_BYTES} byte cap`);
    }
  };
  return {
    scanLiteral(scope, val) {
      if (typeof val !== 'string' || val.length === 0) return;
      checkTemplatePromptInjectionTextJs(scope, val);
      addSeg(scope, val);
    },
    scanTemplate(scope, tpl) {
      if (typeof tpl !== 'string' || tpl.length === 0) return;
      checkTemplatePromptInjectionTextJs(scope, tpl);
      const varRe = /\{([a-zA-Z_][a-zA-Z0-9_.:-]{0,95})\}/g;
      let last = 0;
      const joinedParts = [];
      let m;
      while ((m = varRe.exec(tpl)) !== null) {
        if (m.index > last) {
          const seg = tpl.slice(last, m.index);
          addSeg(scope, seg);
          joinedParts.push(seg);
        }
        last = m.index + m[0].length;
      }
      if (last < tpl.length) {
        const seg = tpl.slice(last);
        addSeg(scope, seg);
        joinedParts.push(seg);
      }
      const joined = joinedParts.join(' ').trim();
      if (joined && joined !== tpl) {
        checkTemplatePromptInjectionTextJs(scope, joined);
      }
    },
  };
}

function scanDslV2VarLiteralsJs(sc, scope, v) {
  if (!v || typeof v !== 'object') return;
  sc.scanLiteral(`${scope}.literal`, v.literal);
  sc.scanTemplate(`${scope}.template`, v.template);
  sc.scanTemplate(`${scope}.fallbackTemplate`, v.fallbackTemplate);
  for (const k of ['default', 'itemWrap', 'join', 'defaultArrayJoin', 'trueValue', 'falseValue', 'replaceTo']) {
    sc.scanLiteral(`${scope}.${k}`, v[k]);
  }
  if (v.subFieldsJoin) sc.scanLiteral(`${scope}.subFieldsJoin.sep`, v.subFieldsJoin.sep);
  if (v.nestedSubValues) sc.scanLiteral(`${scope}.nestedSubValues.join`, v.nestedSubValues.join);
  if (v.cssAllText) sc.scanLiteral(`${scope}.cssAllText.join`, v.cssAllText.join);
  if (v.each && typeof v.each === 'object') scanDslV2VarLiteralsJs(sc, `${scope}.each`, v.each);
  scanDslV2StepsLiteralsJs(sc, scope, v.steps);
}

function scanDslV2StepsLiteralsJs(sc, scope, steps) {
  for (const [si, st] of (steps ?? []).entries()) {
    const sScope = `${scope}.steps[${si}]`;
    for (const k of ['sep', 'to', 'ellipsis', 'default', 'trueValue', 'falseValue']) {
      sc.scanLiteral(`${sScope}.${k}`, st[k]);
    }
    for (const [vi, val] of (st.values ?? []).entries()) {
      sc.scanTemplate(`${sScope}.values[${vi}]`, val);
    }
    for (const [ai, arg] of (st.args ?? []).entries()) {
      sc.scanTemplate(`${sScope}.args[${ai}]`, arg);
    }
    for (const [mk, mv] of Object.entries(st.map ?? {})) {
      if (st.op === 'urlQuery') {
        sc.scanTemplate(`${sScope}.map[${mk}]`, mv);
      } else {
        sc.scanLiteral(`${sScope}.map[${mk}]`, mv);
      }
    }
    sc.scanTemplate(`${sScope}.then`, st.then);
    sc.scanTemplate(`${sScope}.else`, st.else);
    if (st.number) {
      sc.scanLiteral(`${sScope}.number.prefix`, st.number.prefix);
      sc.scanLiteral(`${sScope}.number.suffix`, st.number.suffix);
    }
    if (st.unit) sc.scanLiteral(`${sScope}.unit.unit`, st.unit.unit);
  }
}

function scanDslV2RecordTypesLiteralsJs(sc, scope, rt) {
  if (!rt || typeof rt !== 'object' || Array.isArray(rt)) return;
  for (const [rk, rv] of Object.entries(rt)) {
    if (!rv || typeof rv !== 'object' || Array.isArray(rv)) continue;
    const rScope = `${scope}.${rk}`;
    sc.scanTemplate(`${rScope}.template`, rv.template);
    scanDslV2StepsLiteralsJs(sc, rScope, rv.steps);
    for (const [ivk, ivv] of Object.entries(rv.itemVars ?? {})) {
      scanDslV2VarLiteralsJs(sc, `${rScope}.itemVars.${ivk}`, ivv);
    }
    if (rv.fields) scanDslV2RecordTypesLiteralsJs(sc, `${rScope}.fields`, rv.fields);
  }
}

function scanDslV2KvTableLiteralsJs(sc, scope, kv) {
  if (!kv || typeof kv !== 'object') return;
  sc.scanLiteral(`${scope}.heading`, kv.heading);
  sc.scanLiteral(`${scope}.keyHeader`, kv.keyHeader);
  sc.scanLiteral(`${scope}.valueHeader`, kv.valueHeader);
  for (const [lk, lv] of Object.entries(kv.labels ?? {})) {
    sc.scanLiteral(`${scope}.labels.${lk}`, lv);
  }
}

export function validateDslV2SpecTemplateLiteralsJs(spec, scope, depth = 0) {
  if (!spec || typeof spec !== 'object' || depth > 5) return;
  if (spec.defaults && typeof spec.defaults === 'object') {
    // Scan the shared block as its own branch. Go re-checks every merged branch against the per-branch cap.
    const d = spec.defaults;
    const asSpec = {
      source: d.source,
      collections: d.collections,
      vars: d.vars,
      emit: { ...(d.emit ?? {}), sections: [...(d.emit?.sections ?? []), ...(d.section ? [d.section] : [])] },
    };
    validateDslV2SpecTemplateLiteralsJs(asSpec, `${scope}.defaults`, depth + 1);
  }
  for (const [vi, vr] of (spec.variants ?? []).entries()) {
    validateDslV2SpecTemplateLiteralsJs(vr?.extract, `${scope}.variants[${vi}].extract`, depth + 1);
  }
  const sc = createBranchLiteralScannerJs(scope);
  if (spec.source?.xml?.fields) {
    for (const [fk, f] of Object.entries(spec.source.xml.fields)) {
      sc.scanLiteral(`${scope}.source.xml.fields.${fk}.join`, f?.join);
      sc.scanLiteral(`${scope}.source.xml.fields.${fk}.default`, f?.default);
    }
  }
  for (const [ck, col] of Object.entries(spec.collections ?? {})) {
    if (col?.dedupeBy) sc.scanLiteral(`${scope}.collections.${ck}.dedupeBy.mergeSep`, col.dedupeBy.mergeSep);
    if (col?.tupleRows) {
      const tScope = `${scope}.collections.${ck}.tupleRows`;
      sc.scanLiteral(`${tScope}.emptyHeaderFallback`, col.tupleRows.emptyHeaderFallback);
      sc.scanLiteral(`${tScope}.defaultFirstHeader`, col.tupleRows.defaultFirstHeader);
      sc.scanLiteral(`${tScope}.defaultHeaderFallback`, col.tupleRows.defaultHeaderFallback);
    }
  }
  for (const [vk, vv] of Object.entries(spec.vars ?? {})) {
    scanDslV2VarLiteralsJs(sc, `${scope}.vars.${vk}`, vv);
  }
  const em = spec.emit ?? {};
  for (const k of [
    'titleTemplate',
    'headingTemplate',
    'titleFallbackTemplate',
    'descriptionTemplate',
    'authorTemplate',
    'metaItalicTemplate',
    'blockquoteTemplate',
    'footerItalicTemplate',
  ]) {
    sc.scanTemplate(`${scope}.emit.${k}`, em[k]);
  }
  sc.scanLiteral(`${scope}.emit.bodyFallbackHeading`, em.bodyFallbackHeading);
  for (const [i, b] of (em.metaLine ?? []).entries()) {
    sc.scanLiteral(`${scope}.emit.metaLine[${i}].label`, b.label);
    sc.scanTemplate(`${scope}.emit.metaLine[${i}].template`, b.template);
  }
  for (const [i, b] of (em.bullets ?? []).entries()) {
    sc.scanLiteral(`${scope}.emit.bullets[${i}].label`, b.label);
    sc.scanTemplate(`${scope}.emit.bullets[${i}].template`, b.template);
  }
  for (const [i, kv] of (em.kvTables ?? []).entries()) {
    scanDslV2KvTableLiteralsJs(sc, `${scope}.emit.kvTables[${i}]`, kv);
  }
  for (const [si, sec] of (em.sections ?? []).entries()) {
    const sScope = `${scope}.emit.sections[${si}]`;
    sc.scanLiteral(`${sScope}.heading`, sec.heading);
    sc.scanTemplate(`${sScope}.headingTemplate`, sec.headingTemplate);
    sc.scanLiteral(`${sScope}.emptyText`, sec.emptyText);
    sc.scanTemplate(`${sScope}.itemTemplate`, sec.itemTemplate);
    sc.scanTemplate(`${sScope}.itemBlockTemplate`, sec.itemBlockTemplate);
    sc.scanTemplate(`${sScope}.subsectionHeadingTemplate`, sec.subsectionHeadingTemplate);
    sc.scanTemplate(`${sScope}.subsectionAltHeadingTemplate`, sec.subsectionAltHeadingTemplate);
    if (sec.kvTable) scanDslV2KvTableLiteralsJs(sc, `${sScope}.kvTable`, sec.kvTable);
    if (sec.autoColumns) {
      sc.scanLiteral(`${sScope}.autoColumns.defaultFirstHeader`, sec.autoColumns.defaultFirstHeader);
      sc.scanLiteral(`${sScope}.autoColumns.headerFallback`, sec.autoColumns.headerFallback);
    }
    if (sec.groupBy) {
      sc.scanLiteral(`${sScope}.groupBy.defaultGroup`, sec.groupBy.defaultGroup);
      sc.scanTemplate(`${sScope}.groupBy.headingTemplate`, sec.groupBy.headingTemplate);
    }
    if (sec.dedupeBy) sc.scanLiteral(`${sScope}.dedupeBy.mergeSep`, sec.dedupeBy.mergeSep);
    for (const [ci, col] of (sec.columns ?? []).entries()) {
      sc.scanLiteral(`${sScope}.columns[${ci}].header`, col.header);
      sc.scanTemplate(`${sScope}.columns[${ci}].template`, col.template);
      for (const [oi, outc] of (col.defaultOutcomes ?? []).entries()) {
        sc.scanLiteral(`${sScope}.columns[${ci}].defaultOutcomes[${oi}]`, outc);
      }
    }
    for (const [ivk, ivv] of Object.entries(sec.itemVars ?? {})) {
      scanDslV2VarLiteralsJs(sc, `${sScope}.itemVars.${ivk}`, ivv);
    }
    for (const [rk, rv] of Object.entries(sec.recordFields ?? {})) {
      sc.scanTemplate(`${sScope}.recordFields.${rk}`, rv);
    }
    scanDslV2RecordTypesLiteralsJs(sc, `${sScope}.recordTypes`, sec.recordTypes);
  }
  for (const [li, lt] of (em.linkTemplates ?? []).entries()) {
    sc.scanTemplate(`${scope}.emit.linkTemplates[${li}]`, lt);
  }
  for (const [rk, rv] of Object.entries(em.recordFields ?? {})) {
    sc.scanTemplate(`${scope}.emit.recordFields.${rk}`, rv);
  }
  scanDslV2RecordTypesLiteralsJs(sc, `${scope}.emit.recordTypes`, em.recordTypes);
  if (spec.fallback !== undefined) {
    validateDslV2SpecTemplateLiteralsJs(spec.fallback, `${scope}.fallback`, depth + 1);
  }
}

export function validateDsl1ExtractLiteralsJs(ext, scope, depth = 0) {
  if (!ext || typeof ext !== 'object' || depth > 4) return;
  const sc = createBranchLiteralScannerJs(scope);
  for (const k of [
    'titleTemplate',
    'titleFallbackTemplate',
    'descriptionTemplate',
    'authorTemplate',
    'metaItalicTemplate',
    'blockquoteTemplate',
    'footerItalicTemplate',
  ]) {
    sc.scanTemplate(`${scope}.${k}`, ext[k]);
  }
  for (const [vk, v] of Object.entries(ext.vars ?? {})) {
    sc.scanTemplate(`${scope}.vars.${vk}.template`, v?.template);
    sc.scanTemplate(`${scope}.vars.${vk}.fallbackTemplate`, v?.fallbackTemplate);
    sc.scanLiteral(`${scope}.vars.${vk}.default`, v?.default);
  }
  for (const [i, b] of (ext.bullets ?? []).entries()) {
    sc.scanLiteral(`${scope}.bullets[${i}].label`, b?.label);
    sc.scanTemplate(`${scope}.bullets[${i}].template`, b?.template);
  }
  for (const [si, sec] of (ext.sections ?? []).entries()) {
    const sScope = `${scope}.sections[${si}]`;
    sc.scanLiteral(`${sScope}.heading`, sec?.heading);
    sc.scanTemplate(`${sScope}.headingTemplate`, sec?.headingTemplate);
    sc.scanTemplate(`${sScope}.itemTemplate`, sec?.itemTemplate);
    for (const [ci, col] of (sec?.columns ?? []).entries()) {
      sc.scanLiteral(`${sScope}.columns[${ci}].header`, col?.header);
      sc.scanTemplate(`${sScope}.columns[${ci}].template`, col?.template);
    }
    for (const [rk, rv] of Object.entries(sec?.recordFields ?? {})) {
      sc.scanTemplate(`${sScope}.recordFields.${rk}`, rv);
    }
  }
  for (const [rk, rv] of Object.entries(ext.recordFields ?? {})) {
    sc.scanTemplate(`${scope}.recordFields.${rk}`, rv);
  }
  if (ext.fallbackExtract) {
    validateDsl1ExtractLiteralsJs(ext.fallbackExtract, `${scope}.fallbackExtract`, depth + 1);
  }
}

export function validateManifestTemplateLiteralsJs(m, fileLabel = 'adapter.yaml') {
  if (!m || typeof m !== 'object') return;
  checkTemplatePromptInjectionTextJs(`${fileLabel}.name`, m.name);
  checkTemplatePromptInjectionTextJs(`${fileLabel}.description`, m.description);
  if (m.extract && !(m.routes?.length > 0)) {
    validateDsl1ExtractLiteralsJs(m.extract, `${fileLabel}.extract`, 0);
  }
  for (const [i, r] of (m.routes ?? []).entries()) {
    if (r?.extract) validateDsl1ExtractLiteralsJs(r.extract, `${fileLabel}.routes[${i}].extract`, 0);
  }
  for (const [i, hr] of (m.htmlRoutes ?? []).entries()) {
    const hrScope = `${fileLabel}.htmlRoutes[${i}]`;
    const sc = createBranchLiteralScannerJs(hrScope);
    for (const k of ['titleTemplate', 'titleFallbackTemplate', 'blockquoteTemplate', 'metaItalicTemplate']) {
      sc.scanTemplate(`${hrScope}.${k}`, hr?.[k]);
    }
    for (const [bi, b] of (hr?.bullets ?? []).entries()) {
      sc.scanLiteral(`${hrScope}.bullets[${bi}].label`, b?.label);
      sc.scanTemplate(`${hrScope}.bullets[${bi}].template`, b?.template);
    }
    if (hr?.extract) validateDsl1ExtractLiteralsJs(hr.extract, `${hrScope}.extract`, 0);
  }
}

function validateParallelArraysV2(pa, ctxPath, assertKeysFn) {
  assertKeysFn(pa, DSL_V2_SCHEMA_KEYS.parallelArrays, ctxPath);
  if (pa.maxItems !== undefined && (!Number.isInteger(pa.maxItems) || pa.maxItems < 0 || pa.maxItems > 2000)) {
    throw new Error(`${ctxPath}.maxItems: must be 0..2000`);
  }
  if (pa.priorityFilterAfter !== undefined) {
    assertKeysFn(pa.priorityFilterAfter, DSL_V2_SCHEMA_KEYS.priorityFilterAfter, `${ctxPath}.priorityFilterAfter`);
  }
  if (pa.prefixFilter !== undefined) {
    assertKeysFn(pa.prefixFilter, DSL_V2_SCHEMA_KEYS.prefixFilter, `${ctxPath}.prefixFilter`);
  }
}

export function validateConditionV2(cond, ctxPath, assertKeysFn, meta, opts = {}) {
  const allowVars = opts.allowVars !== false;
  const state = opts.state ?? { leaves: 0 };
  const depth = opts.depth ?? 0;
  if (cond === null || typeof cond !== 'object' || Array.isArray(cond)) {
    throw new Error(`${ctxPath}: condition must be an object`);
  }
  assertKeysFn(cond, DSL_V2_SCHEMA_KEYS.condition, ctxPath);
  if (depth > DSL_V2_CONDITION_MAX_DEPTH) {
    throw new Error(`${ctxPath}: condition nesting exceeds depth ${DSL_V2_CONDITION_MAX_DEPTH}`);
  }
  const isGroup = (Array.isArray(cond.all) && cond.all.length > 0) || (Array.isArray(cond.any) && cond.any.length > 0);
  if (isGroup) {
    for (const k of ['op', 'field', 'fields', 'var', 'value', 'valueVar', 'values', 'num', 'caseInsensitive', 'fieldTypes']) {
      if (cond[k] !== undefined) throw new Error(`${ctxPath}.${k}: an all/any group cannot also set ${k}`);
    }
    for (const key of ['all', 'any']) {
      for (const [i, c] of (cond[key] ?? []).entries()) {
        validateConditionV2(c, `${ctxPath}.${key}[${i}]`, assertKeysFn, meta, { allowVars, state, depth: depth + 1 });
      }
    }
    return;
  }
  state.leaves += 1;
  if (state.leaves > DSL_V2_CONDITION_MAX_LEAVES) {
    throw new Error(`${ctxPath}: condition has more than ${DSL_V2_CONDITION_MAX_LEAVES} leaves`);
  }
  if (cond.fields !== undefined) {
    if ((typeof cond.field === 'string' && cond.field !== '') || (typeof cond.var === 'string' && cond.var !== '')) {
      throw new Error(`${ctxPath}: fields cannot be combined with field or var`);
    }
    if (!Array.isArray(cond.fields) || cond.fields.length === 0 || cond.fields.length > 16) {
      throw new Error(`${ctxPath}: fields must contain 1..16 non-empty field paths`);
    }
    for (const f of cond.fields) {
      if (typeof f !== 'string' || f.trim() === '' || Buffer.byteLength(f, 'utf8') > 256) {
        throw new Error(`${ctxPath}: fields entries must be non-empty strings of <= 256 bytes`);
      }
    }
  }
  if (typeof cond.op !== 'string' || !DSL_V2_CONDITION_OPS.has(cond.op)) {
    const hint = formatDidYouMean(cond.op, DSL_V2_CONDITION_OPS);
    const pfx = meta ? formatLocPrefix(meta.fileLabel, ctxPath, meta.locIndex, 'op', true) : `${ctxPath}.op`;
    throw new Error(`${pfx}: condition op must be one of [${[...DSL_V2_CONDITION_OPS].join(', ')}] (got "${String(cond.op)}")${hint}`);
  }
  if (!allowVars && (cond.var !== undefined || cond.valueVar !== undefined)) {
    throw new Error(`${ctxPath}: var/valueVar are not available in guard or variant conditions`);
  }
  const ciErr = validateConditionCaseInsensitiveV2(cond);
  if (ciErr) throw new Error(`${ctxPath}: ${ciErr}`);
  const ftErr = validateConditionFieldTypesV2(cond);
  if (ftErr) throw new Error(`${ctxPath}: ${ftErr}`);
  if (cond.valueVar !== undefined && (cond.value !== undefined || cond.num !== undefined)) {
    throw new Error(`${ctxPath}: valueVar cannot be combined with value or num`);
  }
  if (cond.op === 'matches') {
    if (cond.valueVar !== undefined) throw new Error(`${ctxPath}: matches takes a literal value pattern, not valueVar`);
    if (typeof cond.value !== 'string' || cond.value.trim() === '') throw new Error(`${ctxPath}.value: matches requires a pattern`);
    if (Buffer.byteLength(cond.value, 'utf8') > DSL_V2_CONDITION_MAX_REGEX_BYTES) {
      throw new Error(`${ctxPath}.value: matches pattern exceeds ${DSL_V2_CONDITION_MAX_REGEX_BYTES} bytes`);
    }
  }
  if (cond.op === 'prerelease' && (cond.value !== undefined || cond.valueVar !== undefined || cond.values !== undefined || cond.num !== undefined)) {
    throw new Error(`${ctxPath}: prerelease takes no value, valueVar, values or num`);
  }
  if (['lenEq', 'lenGte', 'lenLte'].includes(cond.op) && cond.num === undefined && cond.valueVar === undefined) {
    if (cond.value === undefined || !Number.isFinite(Number(cond.value)) || String(cond.value).trim() === '') {
      throw new Error(`${ctxPath}: ${cond.op} requires num, a numeric value, or valueVar`);
    }
  }
}

function validateFilterV2(flt, ctxPath, assertKeysFn, meta) {
  assertKeysFn(flt, DSL_V2_SCHEMA_KEYS.filter, ctxPath);
  for (const [i, c] of (flt.all ?? []).entries()) validateConditionV2(c, `${ctxPath}.all[${i}]`, assertKeysFn, meta);
  for (const [i, c] of (flt.any ?? []).entries()) validateConditionV2(c, `${ctxPath}.any[${i}]`, assertKeysFn, meta);
  if (flt.excludeFieldPrefix !== undefined) assertKeysFn(flt.excludeFieldPrefix, DSL_V2_SCHEMA_KEYS.fieldPrefixFilter, `${ctxPath}.excludeFieldPrefix`);
  if (flt.excludeFieldSuffixes !== undefined) assertKeysFn(flt.excludeFieldSuffixes, DSL_V2_SCHEMA_KEYS.fieldSuffixesFilter, `${ctxPath}.excludeFieldSuffixes`);
  if (flt.tagFilterParam !== undefined) assertKeysFn(flt.tagFilterParam, DSL_V2_SCHEMA_KEYS.tagFilterParam, `${ctxPath}.tagFilterParam`);
}

export const DSL_V2_REGEX_EXTRACT_SOURCES = new Set(['', 'doc_text_and_img_alts', 'probe', 'raw', 'markup']);
// PRIMITIVES-RFC P29 cap; equal to dsl.MaxPlainFieldChars.
export const DSL_V2_MAX_PLAIN_FIELD_CHARS = 32000;

// Mirrors dsl.ValidateTextSanitizeStep: returns a reason string, or '' when valid.
export function validateTextSanitizeStepV2(st) {
  if (!st || typeof st !== 'object') return '';
  if (st.noImages !== undefined && typeof st.noImages !== 'boolean') return 'noImages must be a boolean';
  if (st.publicHttpsImagesOnly !== undefined && typeof st.publicHttpsImagesOnly !== 'boolean') {
    return 'publicHttpsImagesOnly must be a boolean';
  }
  if (st.noImages && st.op !== 'htmlToMd') return 'noImages applies only to op htmlToMd';
  if (st.publicHttpsImagesOnly && st.op !== 'htmlToMd') return 'publicHttpsImagesOnly applies only to op htmlToMd';
  if (st.noImages && st.publicHttpsImagesOnly) return 'noImages and publicHttpsImagesOnly are mutually exclusive';
  if (st.op === 'plainField') {
    if (!Number.isInteger(st.maxChars) || st.maxChars < 1 || st.maxChars > DSL_V2_MAX_PLAIN_FIELD_CHARS) {
      return `plainField requires maxChars 1..${DSL_V2_MAX_PLAIN_FIELD_CHARS}`;
    }
    if (st.mode !== undefined && st.mode !== '' && !DSL_V2_PLAIN_FIELD_MODES.has(st.mode)) {
      return `plainField.mode ${JSON.stringify(String(st.mode))} must be escapeMarkdown, richMarkdown or textLines`;
    }
  }
  if (st.op === 'resolveUrl' && st.mode !== undefined && st.mode !== '' && !DSL_V2_RESOLVE_URL_MODES.has(st.mode)) {
    return `resolveUrl.mode ${JSON.stringify(String(st.mode))} must be encode`;
  }
  return '';
}

// PRIMITIVES-RFC P31 / P32 bounds; equal to dsl.MaxRichTextChars and dsl.MaxRichTextItems.
export const DSL_V2_MAX_RICH_TEXT_CHARS = 32000;
export const DSL_V2_MAX_RICH_TEXT_ITEMS = 8;

// Mirrors dsl.ValidateSelectAllRichText: returns a reason string, or '' when valid.
export function validateSelectAllRichTextV2(sa) {
  if (!sa || typeof sa !== 'object') return '';
  let hasRich = false;
  const fields = sa.fields && typeof sa.fields === 'object' ? sa.fields : {};
  for (const name of Object.keys(fields).sort()) {
    const fs = fields[name];
    if (!fs || typeof fs !== 'object' || fs.cssRichText === undefined || fs.cssRichText === null) continue;
    hasRich = true;
    const at = `fields.${name}.cssRichText`;
    const rt = fs.cssRichText;
    if (!Number.isInteger(rt.maxChars) || rt.maxChars < 1 || rt.maxChars > DSL_V2_MAX_RICH_TEXT_CHARS) {
      return `${at}.maxChars must be 1..${DSL_V2_MAX_RICH_TEXT_CHARS}`;
    }
    const sel = rt.selector ?? '';
    if (typeof sel !== 'string') return `${at}.selector must be a string`;
    if (sel !== '' && sel.trim() !== sel) return `${at}.selector must not start or end with whitespace`;
    if (sel.length > 256) return `${at}.selector must be <= 256 chars`;
    const hasList = (x) => Array.isArray(x) && x.length > 0;
    if (hasList(fs.cssText) || (fs.cssAttr !== undefined && fs.cssAttr !== null) || (fs.cssAllText !== undefined && fs.cssAllText !== null) || (fs.cssAllAttr !== undefined && fs.cssAllAttr !== null) || (fs.dlKv !== undefined && fs.dlKv !== null) || hasList(fs.cssHtmlToMd) || fs.stripTags === true) {
      return `${at} cannot be combined with another reader on the same field`;
    }
  }
  if (hasRich && (!Number.isInteger(sa.maxItems) || sa.maxItems < 1 || sa.maxItems > DSL_V2_MAX_RICH_TEXT_ITEMS)) {
    return `maxItems must be 1..${DSL_V2_MAX_RICH_TEXT_ITEMS} when a field uses cssRichText`;
  }
  return '';
}

// Mirrors dsl.ValidateSelectAllStructuredFields (`dlKv` and `cssAllAttr` on `selectAll` fields).
export function validateSelectAllStructuredFieldsV2(sa) {
  if (!sa || typeof sa !== 'object') return '';
  const fields = sa.fields && typeof sa.fields === 'object' ? sa.fields : {};
  const hasList = (x) => Array.isArray(x) && x.length > 0;
  for (const name of Object.keys(fields).sort()) {
    const fs = fields[name];
    if (!fs || typeof fs !== 'object') continue;
    const otherReaders = hasList(fs.cssText)
      || (fs.cssAttr !== undefined && fs.cssAttr !== null)
      || (fs.cssAllText !== undefined && fs.cssAllText !== null)
      || hasList(fs.cssHtmlToMd)
      || (fs.cssRichText !== undefined && fs.cssRichText !== null)
      || fs.stripTags === true;
    const code = fs.cssAllText?.codeFile;
    if (code !== undefined && code !== '') {
      const at = `fields.${name}.cssAllText`;
      if (typeof code !== 'string' || code.trim() === '' || Buffer.byteLength(code, 'utf8') > 256) return `${at}.codeFile must be 1..256 bytes`;
      if (!dslV2IntIn(fs.cssAllText.limit ?? 0, 0, 2000)) return `${at}.limit must be 0..2000 with codeFile`;
      if (fs.cssAllText.join || (fs.cssAllText.dedupe !== undefined && fs.cssAllText.dedupe !== null)) return `${at}.codeFile cannot be combined with join or dedupe`;
    }
    if (fs.dlKv !== undefined && fs.dlKv !== null) {
      const at = `fields.${name}.dlKv`;
      if (typeof fs.dlKv !== 'object' || Array.isArray(fs.dlKv)) return `${at} must be an object`;
      const css = fs.dlKv.css ?? '';
      if (typeof css !== 'string' || css.length > 256 || (css !== '' && css.trim() === '')) {
        return `${at}.css must be 1..256 chars when set`;
      }
      if (otherReaders || (fs.cssAllAttr !== undefined && fs.cssAllAttr !== null)) {
        return `${at} cannot be combined with another reader on the same field`;
      }
    }
    if (fs.cssAllAttr !== undefined && fs.cssAllAttr !== null) {
      const at = `fields.${name}.cssAllAttr`;
      if (typeof fs.cssAllAttr !== 'object' || Array.isArray(fs.cssAllAttr)) return `${at} must be an object`;
      const sel = fs.cssAllAttr.selector;
      if (typeof sel !== 'string' || sel.trim() === '' || sel.length > 256) return `${at}.selector must be 1..256 chars`;
      const attr = fs.cssAllAttr.attr;
      if (typeof attr !== 'string' || attr.trim() === '' || attr.length > 64) return `${at}.attr must be 1..64 chars`;
      if (!dslV2IntIn(fs.cssAllAttr.limit ?? 0, 0, 500)) return `${at}.limit must be 0..500`;
      if (fs.cssAllAttr.dedupe !== undefined && typeof fs.cssAllAttr.dedupe !== 'boolean') return `${at}.dedupe must be a boolean`;
      const jn = fs.cssAllAttr.join ?? '';
      if (typeof jn !== 'string' || Buffer.byteLength(jn, 'utf8') > 16) return `${at}.join must be <= 16 bytes`;
      if (otherReaders || (fs.dlKv !== undefined && fs.dlKv !== null)) {
        return `${at} cannot be combined with another reader on the same field`;
      }
    }
  }
  return '';
}

// Mirrors dsl.ValidateCSSHTMLToMdExclude, for a var and for a `selectAll` field (selector grammar is checked in Go).
function htmlToMdExcludeErrorV2(v) {
  if (v?.cssHtmlToMdExclude === undefined) return '';
  if (!Array.isArray(v.cssHtmlToMd) || v.cssHtmlToMd.length === 0) return 'cssHtmlToMdExclude requires cssHtmlToMd';
  const ex = v.cssHtmlToMdExclude;
  if (!Array.isArray(ex) || ex.length === 0 || ex.length > 16) return 'cssHtmlToMdExclude must list 1..16 selectors';
  const bad = ex.findIndex((sel) => typeof sel !== 'string' || sel.length === 0 || sel.length > 256);
  return bad < 0 ? '' : `cssHtmlToMdExclude[${bad}] must be 1..256 bytes`;
}

// Mirrors dsl.ValidateSelectAllExcludeCSS (`excludeCss`, `withinCss`, and `parentHeading` on `selectAll`).
export function validateSelectAllExcludeCssV2(sa) {
  if (!sa || typeof sa !== 'object') return '';
  for (const name of Object.keys(sa.fields && typeof sa.fields === 'object' ? sa.fields : {}).sort()) {
    const err = htmlToMdExcludeErrorV2(sa.fields[name]);
    if (err) return `fields.${name}.${err}`;
    const quotes = sa.fields[name]?.cssHtmlToMdQuotes;
    if (quotes === undefined) continue;
    if (typeof quotes !== 'boolean') return `fields.${name}.cssHtmlToMdQuotes must be a boolean`;
    if (quotes && !(Array.isArray(sa.fields[name].cssHtmlToMd) && sa.fields[name].cssHtmlToMd.length > 0)) {
      return `fields.${name}.cssHtmlToMdQuotes requires cssHtmlToMd`;
    }
  }
  if (sa.withinCss !== undefined) {
    if (typeof sa.withinCss !== 'string' || sa.withinCss.trim() === '' || Buffer.byteLength(sa.withinCss, 'utf8') > 256) {
      return 'withinCss must be 1..256 bytes';
    }
  }
  if (sa.parentHeading !== undefined && sa.parentHeading !== null) {
    const ph = sa.parentHeading;
    if (typeof ph !== 'object' || Array.isArray(ph)) return 'parentHeading must be an object';
    if (ph.parentCss !== undefined && (typeof ph.parentCss !== 'string' || ph.parentCss.trim() === '' || Buffer.byteLength(ph.parentCss, 'utf8') > 256)) {
      return 'parentHeading.parentCss must be 1..256 bytes';
    }
    if (typeof ph.headingCss !== 'string' || ph.headingCss.trim() === '' || Buffer.byteLength(ph.headingCss, 'utf8') > 256) {
      return 'parentHeading.headingCss must be 1..256 bytes';
    }
    if (typeof ph.intoField !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(ph.intoField) ||
      ph.intoField === '__proto__' || ph.intoField === 'constructor' || ph.intoField === 'prototype') {
      return 'parentHeading.intoField must be a 1..64-char ASCII identifier';
    }
    if (sa.fields && typeof sa.fields === 'object' && Object.prototype.hasOwnProperty.call(sa.fields, ph.intoField)) {
      return `parentHeading.intoField collides with fields.${ph.intoField}`;
    }
  }
  if (sa.labelField !== undefined) {
    if (typeof sa.labelField !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(sa.labelField)) {
      return 'labelField must be a 1..64-char ASCII identifier';
    }
    if ((sa.fields && Object.prototype.hasOwnProperty.call(sa.fields, sa.labelField)) || sa.parentHeading?.intoField === sa.labelField) {
      return 'labelField collides with another field';
    }
  }
  if (sa.excludeCss === undefined) return '';
  const ex = sa.excludeCss;
  if (!Array.isArray(ex) || ex.length === 0 || ex.length > 16) {
    return 'excludeCss must list 1..16 selectors';
  }
  for (let i = 0; i < ex.length; i++) {
    const sel = ex[i];
    if (typeof sel !== 'string' || sel.length === 0 || sel.length > 256) {
      return `excludeCss[${i}] must be 1..256 bytes`;
    }
  }
  return '';
}

// Mirrors dsl.ValidateHTMLTableExt (`allTables`, `slidingPairs`, `minCols`, `rowHrefField` on `tables`).
export function validateHtmlTableExtV2(tb) {
  if (!tb || typeof tb !== 'object') return '';
  if (tb.allTables !== undefined && typeof tb.allTables !== 'boolean') {
    return 'allTables must be a boolean';
  }
  if (tb.slidingPairs !== undefined && typeof tb.slidingPairs !== 'boolean') {
    return 'slidingPairs must be a boolean';
  }
  if (tb.slidingPairs === true && tb.mode !== 'kv') {
    return 'slidingPairs requires mode "kv"';
  }
  if (tb.minCols !== undefined) {
    if (!Number.isInteger(tb.minCols) || tb.minCols < 0 || tb.minCols > 32) {
      return 'minCols must be 0..32';
    }
    if (tb.minCols > 0 && tb.mode === 'kv') {
      return 'minCols is not valid with mode "kv"';
    }
  }
  if (tb.rowHrefField !== undefined && tb.rowHrefField !== '') {
    if (tb.mode === 'kv') {
      return 'rowHrefField is not valid with mode "kv"';
    }
    if (typeof tb.rowHrefField !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(tb.rowHrefField) ||
      tb.rowHrefField === '__proto__' || tb.rowHrefField === 'constructor' || tb.rowHrefField === 'prototype') {
      return 'rowHrefField must be a 1..64-char ASCII identifier';
    }
  }
  for (const k of ['minRows', 'nth']) {
    if (tb[k] !== undefined && (!Number.isInteger(tb[k]) || tb[k] < 0 || tb[k] > 10)) return `${k} must be 0..10`;
  }
  if (tb.nth > 0 && tb.allTables === true) return 'nth cannot be combined with allTables';
  if (tb.withinFirst !== undefined) {
    const ok = Array.isArray(tb.withinFirst) && tb.withinFirst.length <= 12 &&
      tb.withinFirst.every((s) => typeof s === 'string' && s.trim() !== '' && Buffer.byteLength(s, 'utf8') <= 256);
    if (!ok) return 'withinFirst must list at most 12 supported CSS selectors of 1..256 bytes';
  }
  if (tb.css !== undefined && tb.css !== '') {
    if (typeof tb.css !== 'string' || Buffer.byteLength(tb.css, 'utf8') > 256) {
      return 'css must be <= 256 bytes';
    }
  }
  return '';
}

// Mirrors dsl.ValidateTitleStep (`rejectNegativeTitle` and `cleanCompositeTitle`).
export function validateTitleStepV2(st) {
  if (!st) return '';
  if (st.op !== 'rejectNegativeTitle' && st.op !== 'cleanCompositeTitle') {
    return st.valuesVar !== undefined ? 'valuesVar applies only to rejectNegativeTitle and cleanCompositeTitle' : '';
  }
  if (st.valuesVar !== undefined) {
    const vv = st.valuesVar;
    if (typeof vv !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]{0,63}$/.test(vv) || vv === '__proto__' || vv === 'constructor' || vv === 'prototype') {
      return `${st.op}.valuesVar must be a 1..64-char ASCII identifier`;
    }
  }
  if (st.values !== undefined) {
    if (!Array.isArray(st.values) || st.values.length > 32) {
      return `${st.op}.values allows at most 32 non-empty entries of <= 128 bytes`;
    }
    for (const sv of st.values) {
      if (typeof sv !== 'string' || sv.trim() === '' || utf8ByteLength(sv) > 128) {
        return `${st.op}.values allows at most 32 non-empty entries of <= 128 bytes`;
      }
    }
  }
  if (st.op === 'rejectNegativeTitle') {
    if (st.maxChars !== undefined && st.maxChars !== 0) {
      return `${st.op}.maxChars is not valid on rejectNegativeTitle`;
    }
    return '';
  }
  if (st.maxChars !== undefined && (!Number.isInteger(st.maxChars) || st.maxChars < 0 || st.maxChars > 32000)) {
    return `${st.op}.maxChars must be 0..32000`;
  }
  return '';
}

// Mirrors dsl.ValidateURLQueryStep.
export function validateUrlQueryStepV2(st) {
  if (!st || typeof st !== 'object') return '';
  if (st.ifAbsent !== undefined && typeof st.ifAbsent !== 'boolean') return 'ifAbsent must be a boolean';
  if (st.op !== 'urlQuery') {
    if ((st.key !== undefined && st.key !== '') || st.ifAbsent === true) {
      return 'key and ifAbsent are only valid on op urlQuery';
    }
    return '';
  }
  const hasMap = st.map !== undefined && st.map !== null && Object.keys(st.map).length > 0;
  const hasValues = Array.isArray(st.values) && st.values.length > 0;
  switch (st.mode) {
    case 'get': {
      const k = st.key;
      if (typeof k !== 'string' || k.trim() === '' || Buffer.byteLength(k, 'utf8') > 128) {
        return 'urlQuery.key must be 1..128 bytes for mode get';
      }
      if (hasMap || hasValues || st.ifAbsent === true) return 'urlQuery mode get cannot set map, values or ifAbsent';
      return '';
    }
    case 'set': {
      if (!st.map || typeof st.map !== 'object' || Array.isArray(st.map)) return 'urlQuery.map must have 1..16 entries for mode set';
      const keys = Object.keys(st.map).sort();
      if (keys.length === 0 || keys.length > 16) return 'urlQuery.map must have 1..16 entries for mode set';
      for (const k of keys) {
        const v = st.map[k];
        if (k.trim() === '' || Buffer.byteLength(k, 'utf8') > 128 || typeof v !== 'string' || Buffer.byteLength(v, 'utf8') > 256) {
          return 'urlQuery.map keys must be 1..128 bytes and values <= 256 bytes';
        }
      }
      if ((st.key !== undefined && st.key !== '') || hasValues) return 'urlQuery mode set cannot set key or values';
      return '';
    }
    case 'delete': {
      if (!Array.isArray(st.values) || st.values.length === 0 || st.values.length > 16) {
        return 'urlQuery.values must have 1..16 keys for mode delete';
      }
      for (const v of st.values) {
        if (typeof v !== 'string' || v.trim() === '' || Buffer.byteLength(v, 'utf8') > 128) {
          return 'urlQuery.values entries must be 1..128 bytes';
        }
      }
      if ((st.key !== undefined && st.key !== '') || hasMap || st.ifAbsent === true) {
        return 'urlQuery mode delete cannot set key, map or ifAbsent';
      }
      return '';
    }
    default:
      return 'urlQuery.mode must be get, set or delete';
  }
}

// PRIMITIVES-RFC P33 bounds; equal to dsl.MaxRegexSplitParts, dsl.MaxRegexSplitTemplateBytes and
// dsl.MaxRegexPatternBytes.
export const DSL_V2_REGEX_SPLIT_LIMITS = Object.freeze({ maxParts: 64, maxTemplateBytes: 512, maxPatternBytes: 512 });

// Mirrors dsl.ValidateRegexSplit: returns a reason string, or '' when valid. RE2 syntax itself is checked by the Go
// compiler (as for the regex step); JS rejects lookaround / backreferences and patterns that match "".
export function validateRegexSplitV2(v) {
  const rs = v?.regexSplit;
  if (rs === undefined || rs === null) return '';
  const L = DSL_V2_REGEX_SPLIT_LIMITS;
  if (typeof rs !== 'object' || Array.isArray(rs)) return 'regexSplit must be an object';
  if (typeof rs.template !== 'string' || rs.template.trim() === '') return 'regexSplit.template is required';
  if (Buffer.byteLength(rs.template, 'utf8') > L.maxTemplateBytes) return `regexSplit.template must be <= ${L.maxTemplateBytes} bytes`;
  if (typeof rs.pattern !== 'string' || rs.pattern.length === 0 || Buffer.byteLength(rs.pattern, 'utf8') > L.maxPatternBytes) {
    return `regexSplit.pattern: regex pattern must be 1..${L.maxPatternBytes} bytes`;
  }
  if (/\(\?[=!<]|\\[1-9]/.test(rs.pattern)) return 'regexSplit.pattern: RE2 has no lookaround or backreferences';
  let matchesEmpty = false;
  try {
    matchesEmpty = new RegExp(rs.pattern.replace(/\(\?P</g, '(?<'), 'u').test('');
  } catch {
    matchesEmpty = false; // left to the Go compiler
  }
  if (matchesEmpty) return 'regexSplit.pattern must not match the empty string';
  if (!Number.isInteger(rs.limit) || rs.limit < 1 || rs.limit > L.maxParts) return `regexSplit.limit must be 1..${L.maxParts}`;
  if (v.each === undefined || v.each === null) return 'regexSplit requires each';
  const has = (k) => hasEachKeyValue(v, k);
  if (has('paths') || has('embeddedPaths') || has('jsonLdPaths') || has('template') || has('literal') || has('lenOf') || has('coalesceVars')) {
    return 'regexSplit cannot be combined with paths, embeddedPaths, jsonLdPaths, template, literal, lenOf or coalesceVars';
  }
  return '';
}

// PRIMITIVES-RFC P34 modes; equal to dsl.ValidateToIntStep.
export const DSL_V2_TO_INT_MODES = new Set(['strict', 'truncate']);

// DSL v2 batch 16 `formatDate` layout table: the names of dsl.DateLayoutTable, in order (a hub test pins the match).
// A new layout is one row in date_layouts.go plus its name here.
export const DSL_V2_DATE_LAYOUTS = Object.freeze([
  'epoch', 'epochSeconds', 'epochMillis', 'aspNetDate', 'rfc3339', 'rfc1123', 'rfc822', 'isoDate', 'isoDateTimeLocal', 'mdy',
  'mdyTime', 'yyyymmdd', 'humanDate', 'dayMonthYear',
]);
// Equal to dsl.MaxDateLayouts.
export const DSL_V2_MAX_DATE_LAYOUTS = 8;

// Mirrors dsl.parseDateBound: `YYYY-MM-DD` or `YYYY-MM-DDTHH:MM:SSZ`, calendar-valid; returns Unix seconds or null.
function parseDateBoundV2(s) {
  if (typeof s !== 'string') return null;
  const m = /^(\d{4})-(\d{2})-(\d{2})(?:T(\d{2}):(\d{2}):(\d{2})Z)?$/.exec(s);
  if (!m) return null;
  const [y, mo, d] = [Number(m[1]), Number(m[2]), Number(m[3])];
  const [h, mi, se] = m[4] === undefined ? [0, 0, 0] : [Number(m[4]), Number(m[5]), Number(m[6])];
  const leap = (y % 4 === 0 && y % 100 !== 0) || y % 400 === 0;
  const dim = [31, leap ? 29 : 28, 31, 30, 31, 30, 31, 31, 30, 31, 30, 31];
  if (mo < 1 || mo > 12 || d < 1 || d > dim[mo - 1] || h > 23 || mi > 59 || se > 59) return null;
  const dt = new Date(0);
  dt.setUTCFullYear(y, mo - 1, d);
  dt.setUTCHours(h, mi, se, 0);
  return Math.floor(dt.getTime() / 1000);
}

// Mirrors dsl.ValidateDateFormatSpec (DSL v2 batch 16 `date.layouts`, `date.min`, `date.max`): a reason, or ''.
export function validateDateFormatV2(ds) {
  if (ds === undefined || ds === null || typeof ds !== 'object') return '';
  if (ds.output === 'isoPassThrough' || ds.output === 'communityPassThrough') {
    // Mirrors dsl.validateDatePassThrough (DSL v2 batch 19 & batch 25).
    const set = (v) => v !== undefined && v !== null && v !== '' && !(Array.isArray(v) && v.length === 0);
    if (set(ds.layouts) || set(ds.inputLayouts) || set(ds.epochUnit) || set(ds.min) || set(ds.max)) {
      return `date.output ${ds.output} cannot be combined with layouts, inputLayouts, epochUnit, min or max`;
    }
  }
  const layouts = ds.layouts;
  if (Array.isArray(layouts) && layouts.length > 0) {
    if (layouts.length > DSL_V2_MAX_DATE_LAYOUTS) return `date.layouts must have at most ${DSL_V2_MAX_DATE_LAYOUTS} entries`;
    const hasInput = Array.isArray(ds.inputLayouts) && ds.inputLayouts.length > 0;
    if (hasInput || (ds.epochUnit !== undefined && ds.epochUnit !== '')) {
      return 'date.layouts cannot be combined with inputLayouts or epochUnit';
    }
    const seen = new Set();
    for (const [i, name] of layouts.entries()) {
      if (!DSL_V2_DATE_LAYOUTS.includes(name)) {
        return `date.layouts[${i}] ${JSON.stringify(String(name))} is not a known layout (${DSL_V2_DATE_LAYOUTS.join(', ')})`;
      }
      if (seen.has(name)) return `date.layouts[${i}] ${JSON.stringify(name)} is repeated`;
      seen.add(name);
    }
  } else if (layouts !== undefined && layouts !== null && !Array.isArray(layouts)) {
    return 'date.layouts must be a list';
  }
  let lo = null;
  let hi = null;
  if (ds.min !== undefined && ds.min !== '') {
    lo = parseDateBoundV2(ds.min);
    if (lo === null) return `date.min ${JSON.stringify(String(ds.min))} must be YYYY-MM-DD or YYYY-MM-DDTHH:MM:SSZ`;
  }
  if (ds.max !== undefined && ds.max !== '') {
    hi = parseDateBoundV2(ds.max);
    if (hi === null) return `date.max ${JSON.stringify(String(ds.max))} must be YYYY-MM-DD or YYYY-MM-DDTHH:MM:SSZ`;
  }
  if (lo !== null && hi !== null && lo > hi) return 'date.min must not be after date.max';
  return '';
}

// PRIMITIVES-RFC P30 JSON type names; equal to dsl.ValidatePathTypes.
export const DSL_V2_PATH_TYPES = Object.freeze(['string', 'number', 'bool', 'array', 'object']);

// Mirrors dsl.validateJSONTypeList: the shared P30 type-name list check (`pathTypes`, P3 `fieldTypes`).
function validateJSONTypeListV2(name, pt) {
  if (!Array.isArray(pt)) return `${name} must be a list`;
  if (pt.length > DSL_V2_PATH_TYPES.length) return `${name} allows at most ${DSL_V2_PATH_TYPES.length} entries`;
  const seen = new Set();
  for (const t of pt) {
    if (!DSL_V2_PATH_TYPES.includes(t)) return `${name} entry ${JSON.stringify(String(t))} must be string, number, bool, array or object`;
    if (seen.has(t)) return `${name} repeats ${JSON.stringify(t)}`;
    seen.add(t);
  }
  return '';
}

// Mirrors dsl.ValidatePathTypes: returns a reason string, or '' when valid.
export function validatePathTypesV2(v) {
  const pt = v?.pathTypes;
  if (pt === undefined || pt === null || (Array.isArray(pt) && pt.length === 0)) return '';
  const hasPaths = Array.isArray(v.paths) && v.paths.length > 0;
  if (!hasPaths && (typeof v.lenOf !== 'string' || v.lenOf === '')) return 'pathTypes requires paths or lenOf';
  return validateJSONTypeListV2('pathTypes', pt);
}

// Mirrors dsl.ValidateConditionFieldTypes (PRIMITIVES-RFC P3 `fieldTypes`): returns a reason string, or ''.
export function validateConditionFieldTypesV2(c) {
  const ft = c?.fieldTypes;
  if (ft === undefined || ft === null || (Array.isArray(ft) && ft.length === 0)) return '';
  const hasField = typeof c.field === 'string' && c.field !== '';
  const hasFields = Array.isArray(c.fields) && c.fields.length > 0;
  if ((!hasField && !hasFields) || c.var !== undefined) return 'fieldTypes requires field (and no var)';
  return validateJSONTypeListV2('fieldTypes', ft);
}

// Mirrors dsl.ValidateFallbackUnlessVars (PRIMITIVES-RFC P27): returns a reason string, or '' when valid.
export function validateFallbackUnlessVarsV2(spec) {
  const list = spec?.guard?.fallbackUnlessVars;
  if (!Array.isArray(list) || list.length === 0) return '';
  if (spec.fallback === undefined || spec.fallback === null) return 'guard.fallbackUnlessVars requires a fallback';
  if (list.length > 16) return 'guard.fallbackUnlessVars allows at most 16 vars';
  const seen = new Set();
  for (const name of list) {
    if (!spec.vars || !Object.prototype.hasOwnProperty.call(spec.vars, name)) {
      return `guard.fallbackUnlessVars names undeclared var ${JSON.stringify(String(name))}`;
    }
    if (seen.has(name)) return `guard.fallbackUnlessVars repeats ${JSON.stringify(name)}`;
    seen.add(name);
  }
  return '';
}

// PRIMITIVES-RFC P25/P26 caps; equal to the constants in internal/extract/dsl/script_state.go.
export const DSL_V2_SCRIPT_STATE_LIMITS = Object.freeze({
  jsonLdSpecs: 4, jsonLdTypes: 8, jsonLdNodes: 100, jsonLdTokenChars: 64,
  jsonLdRefPaths: 12, jsonLdRefPathSegments: 4, jsonLdRefPathChars: 128,
  jsObjectSpecs: 4, jsObjectLocators: 4, jsObjectAnchorChars: 128, jsObjectOccurrences: 32, jsObjectBytes: 1500000, jsObjectDepth: 64, jsObjectRequirePaths: 4,
  nuxtDataSpecs: 4, nuxtDataObjects: 200,
});

function scriptStateNameReason(name, at) {
  if (name === '' || name.length > 64 || name.startsWith('$') || /[.[\]* \t]/.test(name)) {
    return `${at}: name must be 1..64 chars without '$' prefix, dots, brackets, '*' or spaces`;
  }
  return '';
}

function scriptStateTokenReason(tok, at) {
  const L = DSL_V2_SCRIPT_STATE_LIMITS;
  if (typeof tok !== 'string' || tok === '' || tok.length > L.jsonLdTokenChars || tok.trim() !== tok) {
    return `${at} entries must be 1..${L.jsonLdTokenChars} chars without surrounding whitespace`;
  }
  for (let i = 0; i < tok.length; i++) {
    const c = tok.charCodeAt(i);
    if (c < 0x20 || c > 0x7e) return `${at} entries must be printable ASCII`;
  }
  return '';
}

const isIntIn = (n, lo, hi) => n === undefined || (Number.isInteger(n) && n >= lo && n <= hi);

// `guard.rejectSmallPage` caps; equal to the constants in internal/extract/dsl/small_page_guard.go.
export const DSL_V2_SMALL_PAGE_LIMITS = Object.freeze({ rules: 4, needles: 16, needleChars: 128, bytes: 65536 });

// Mirrors dsl.ValidateAllowMountShell (`guard.allowMountShell`): returns a reason string, or ''.
export function allowMountShellReason(guard) {
  if (guard.allowMountShell === true && (guard.rejectNegativeShell !== true || !guard.requireVars?.length)) {
    return 'guard.allowMountShell needs rejectNegativeShell and requireVars';
  }
  return '';
}

// Mirrors dsl.ValidateReplaceLinks (`emit.replaceLinks`): returns a reason string, or ''.
export function replaceLinksReason(spec) {
  const kind = spec.source?.kind;
  if (spec.emit?.replaceLinks !== undefined && typeof spec.emit.replaceLinks !== 'boolean') return 'emit.replaceLinks must be a boolean';
  if (spec.emit?.replaceLinks === true && kind && kind !== 'html' && kind !== 'hydration') {
    return 'emit.replaceLinks needs source.kind html or hydration';
  }
  return '';
}

// Mirrors dsl.ValidateRejectSmallPage (`guard.rejectSmallPage`): returns a reason string, or ''.
export function rejectSmallPageReason(rules) {
  if (rules === undefined || rules === null) return '';
  const L = DSL_V2_SMALL_PAGE_LIMITS;
  const at = 'guard.rejectSmallPage';
  if (!Array.isArray(rules) || rules.length === 0 || rules.length > L.rules) return `${at} needs 1..${L.rules} rules`;
  for (const [i, r] of rules.entries()) {
    if (!Number.isInteger(r?.maxBytes) || r.maxBytes < 1 || r.maxBytes > L.bytes) return `${at}[${i}].maxBytes must be 1..${L.bytes}`;
    const unless = r.unlessAny ?? [];
    if (!Array.isArray(r.anyOf) || r.anyOf.length === 0 || r.anyOf.length > L.needles || !Array.isArray(unless) || unless.length > L.needles) {
      return `${at}[${i}] needs 1..${L.needles} anyOf texts and at most ${L.needles} unlessAny texts`;
    }
    for (const nd of [...r.anyOf, ...unless]) {
      if (typeof nd !== 'string' || nd.trim() === '' || nd.length > L.needleChars || !/^[\x20-\x7e]+$/.test(nd)) {
        return `${at}[${i}] texts must be 1..${L.needleChars} printable ASCII chars`;
      }
    }
  }
  return '';
}

const JSON_LD_REF_PATH = /^[A-Za-z][A-Za-z0-9_-]*(?:\.[A-Za-z][A-Za-z0-9_-]*)*$/;

// Mirrors validateJSONLdGraphOptions in internal/extract/dsl/jsonld_graph.go.
function jsonLdGraphReason(js, at) {
  const L = DSL_V2_SCRIPT_STATE_LIMITS;
  const refs = js.resolveRefs ?? [];
  if (js.microdata !== undefined && typeof js.microdata !== 'boolean') return `${at}.microdata must be a boolean`;
  if (js.microdata && (js.expandItemLists || js.nested || refs.length > 0)) {
    return `${at}.microdata cannot be combined with expandItemLists, nested or resolveRefs`;
  }
  if (js.exactTypes !== true) {
    if (js.nested) return `${at}.nested requires exactTypes`;
    if (refs.length > 0) return `${at}.resolveRefs requires exactTypes`;
    return '';
  }
  if (js.expandItemLists) return `${at}.exactTypes cannot be combined with expandItemLists`;
  if (!Array.isArray(refs) || refs.length > L.jsonLdRefPaths) return `${at}.resolveRefs allows at most ${L.jsonLdRefPaths} paths`;
  for (const p of refs) {
    if (typeof p !== 'string' || p.length > L.jsonLdRefPathChars || !JSON_LD_REF_PATH.test(p) || p.split('.').length > L.jsonLdRefPathSegments) {
      return `${at}.resolveRefs entries must be plain dotted field paths of 1..${L.jsonLdRefPathSegments} segments and at most ${L.jsonLdRefPathChars} chars`;
    }
  }
  return '';
}

// Mirrors dsl.ValidateHTMLScriptState (P25 `jsonLd`, P26 `jsObjects`): returns a reason string, or ''.
export function validateHtmlScriptStateV2(hs, scope) {
  if (!hs || typeof hs !== 'object') return '';
  if (hs.reactSuspense !== undefined && typeof hs.reactSuspense !== 'boolean') return `${scope}.reactSuspense must be a boolean`;
  if (hs.reactSuspense && hs.cleanPreset) return `${scope}.reactSuspense rewrites the page for the readers of this source, so not with cleanPreset`;
  const L = DSL_V2_SCRIPT_STATE_LIMITS;
  const jsonLd = hs.jsonLd ?? {};
  const jsObjects = hs.jsObjects ?? {};
  const ldNames = Object.keys(jsonLd).sort();
  if (ldNames.length > L.jsonLdSpecs) return `${scope}.jsonLd allows at most ${L.jsonLdSpecs} entries`;
  for (const name of ldNames) {
    const js = jsonLd[name] ?? {};
    const at = `${scope}.jsonLd.${name}`;
    const nm = scriptStateNameReason(name, at);
    if (nm) return nm;
    if (!Array.isArray(js.types) || js.types.length === 0 || js.types.length > L.jsonLdTypes) {
      return `${at}.types needs 1..${L.jsonLdTypes} entries`;
    }
    for (const t of js.types) {
      const r = scriptStateTokenReason(t, `${at}.types`);
      if (r) return r;
    }
    if (js.scriptContains !== undefined && js.scriptContains !== '') {
      const r = scriptStateTokenReason(js.scriptContains, `${at}.scriptContains`);
      if (r) return r;
    }
    if (!isIntIn(js.maxNodes, 0, L.jsonLdNodes)) return `${at}.maxNodes must be 0..${L.jsonLdNodes}`;
    const graph = jsonLdGraphReason(js, at);
    if (graph) return graph;
  }
  const joNames = Object.keys(jsObjects).sort();
  if (joNames.length > L.jsObjectSpecs) return `${scope}.jsObjects allows at most ${L.jsObjectSpecs} entries`;
  for (const name of joNames) {
    const jo = jsObjects[name] ?? {};
    const at = `${scope}.jsObjects.${name}`;
    const nm = scriptStateNameReason(name, at);
    if (nm) return nm;
    if (Object.prototype.hasOwnProperty.call(jsonLd, name)) return `${at}: name is also a jsonLd entry`;
    if (!Array.isArray(jo.locate) || jo.locate.length === 0 || jo.locate.length > L.jsObjectLocators) {
      return `${at}.locate needs 1..${L.jsObjectLocators} locators`;
    }
    for (const [i, loc] of jo.locate.entries()) {
      const la = `${at}.locate[${i}]`;
      const anchor = loc?.anchor;
      if (typeof anchor !== 'string' || anchor === '' || new TextEncoder().encode(anchor).length > L.jsObjectAnchorChars) {
        return `${la}.anchor must be 1..${L.jsObjectAnchorChars} bytes`;
      }
      if (anchor.trim() !== anchor) return `${la}.anchor must not start or end with whitespace`;
      if (/[{}\r\n\0]/.test(anchor)) return `${la}.anchor must not contain braces, newlines or NUL`;
      if (!isIntIn(loc.maxBytes, 0, L.jsObjectBytes)) return `${la}.maxBytes must be 0..${L.jsObjectBytes}`;
      if (loc.jsLiteral !== undefined && typeof loc.jsLiteral !== 'boolean') return `${la}.jsLiteral must be a boolean`;
      if (loc.jsLiteral && (!loc.assign || jo.allowArray)) return `${la}.jsLiteral needs assign and an object, not allowArray`;
      if (loc.scriptTag !== undefined && typeof loc.scriptTag !== 'boolean') return `${la}.scriptTag must be a boolean`;
      if (loc.scriptTag && (loc.assign || jo.allowArray)) return `${la}.scriptTag reads one JSON object, so not with assign or allowArray`;
      if (loc.attribute !== undefined && typeof loc.attribute !== 'boolean') return `${la}.attribute must be a boolean`;
      if (loc.attribute && (loc.assign || loc.scriptTag || jo.allowArray)) return `${la}.attribute reads one JSON object, so not with assign, scriptTag or allowArray`;
      if (jo.nextFlight && (loc.scriptTag || loc.attribute)) return `${la}: nextFlight reads the page's data stream, so not with scriptTag or attribute`;
      if (!isIntIn(loc.maxOccurrences, 0, L.jsObjectOccurrences)) return `${la}.maxOccurrences must be 0..${L.jsObjectOccurrences}`;
    }
    if (!isIntIn(jo.maxDepth, 0, L.jsObjectDepth)) return `${at}.maxDepth must be 0..${L.jsObjectDepth}`;
    if (jo.allowArray !== undefined && typeof jo.allowArray !== 'boolean') return `${at}.allowArray must be a boolean`;
    if (jo.nextFlight !== undefined && typeof jo.nextFlight !== 'boolean') return `${at}.nextFlight must be a boolean`;
    const rp = jo.requirePaths ?? [];
    if (!Array.isArray(rp) || rp.length > L.jsObjectRequirePaths || (rp.length > 0 && jo.allowArray)) {
      return `${at}.requirePaths allows at most ${L.jsObjectRequirePaths} paths and no allowArray`;
    }
    for (const p of rp) {
      if (typeof p !== 'string' || p.trim() === '' || p.length > 256) return `${at}.requirePaths entries must be 1..256 chars`;
    }
  }
  const nuxtData = hs.nuxtData ?? {};
  const ndNames = Object.keys(nuxtData).sort();
  if (ndNames.length > L.nuxtDataSpecs) return `${scope}.nuxtData allows at most ${L.nuxtDataSpecs} entries`;
  for (const name of ndNames) {
    const nd = nuxtData[name] ?? {};
    const at = `${scope}.nuxtData.${name}`;
    const nm = scriptStateNameReason(name, at);
    if (nm) return nm;
    if (Object.prototype.hasOwnProperty.call(jsonLd, name)) return `${at}: name is also a jsonLd entry`;
    if (Object.prototype.hasOwnProperty.call(jsObjects, name)) return `${at}: name is also a jsObjects entry`;
    if (nd.scriptId !== undefined && nd.scriptId !== '') {
      const r = scriptStateTokenReason(nd.scriptId, `${at}.scriptId`);
      if (r) return r;
    }
    if (!isIntIn(nd.maxBytes, 0, L.jsObjectBytes)) return `${at}.maxBytes must be 0..${L.jsObjectBytes}`;
    if (!isIntIn(nd.maxObjects, 0, L.nuxtDataObjects)) return `${at}.maxObjects must be 0..${L.nuxtDataObjects}`;
  }
  for (const name of Object.keys(hs.selectAll ?? {}).sort()) {
    if (Object.prototype.hasOwnProperty.call(jsonLd, name)) return `${scope}.jsonLd.${name}: name is also a selectAll entry`;
    if (Object.prototype.hasOwnProperty.call(jsObjects, name)) return `${scope}.jsObjects.${name}: name is also a selectAll entry`;
    if (Object.prototype.hasOwnProperty.call(nuxtData, name)) return `${scope}.nuxtData.${name}: name is also a selectAll entry`;
  }
  return '';
}

function validateDslV2Var(v, ctxPath, assertKeysFn, meta) {
  const eachReason = validateEachSpecV2(v, 0);
  if (eachReason) throw new Error(`${ctxPath}: ${eachReason}`);
  validateDslV2VarBody(v, ctxPath, assertKeysFn, meta);
}

function validateDslV2VarBody(v, ctxPath, assertKeysFn, meta) {
  assertKeysFn(v, DSL_V2_SCHEMA_KEYS.varSpec, ctxPath);
  if (v.collectLinks !== undefined) {
    if (typeof v.collectLinks !== 'boolean') {
      throw new Error(`${ctxPath}.collectLinks: must be a boolean`);
    }
    const convertsHtml = v.format === 'html_to_md' || (Array.isArray(v.steps) && v.steps.some((st) => st && st.op === 'htmlToMd'));
    if (v.collectLinks && !convertsHtml) {
      throw new Error(`${ctxPath}.collectLinks: requires format html_to_md or an htmlToMd step`);
    }
  }
  if (v.eachEntries !== undefined && typeof v.eachEntries !== 'boolean') {
    throw new Error(`${ctxPath}.eachEntries: must be a boolean`);
  }
  if (v.dedupe !== undefined) assertKeysFn(v.dedupe, DSL_V2_SCHEMA_KEYS.eachDedupe, `${ctxPath}.dedupe`);
  if (v.each !== undefined) validateDslV2VarBody(v.each, `${ctxPath}.each`, assertKeysFn, meta);
  if (v.eachVars !== undefined) {
    if (v.eachVars === null || typeof v.eachVars !== 'object' || Array.isArray(v.eachVars)) {
      throw new Error(`${ctxPath}.eachVars: must be a map of name -> var`);
    }
    for (const name of Object.keys(v.eachVars).sort()) {
      validateDslV2VarBody(v.eachVars[name], `${ctxPath}.eachVars.${name}`, assertKeysFn, meta);
    }
  }
  const pathTypesErr = validatePathTypesV2(v);
  if (pathTypesErr) throw new Error(`${ctxPath}.${pathTypesErr}`);
  const aggregateVarErr = validateAggregateVarV2(v);
  if (aggregateVarErr) throw new Error(`${ctxPath}: ${aggregateVarErr}`);
  if (v.regexSplit !== undefined && v.regexSplit !== null && typeof v.regexSplit === 'object') {
    assertKeysFn(v.regexSplit, DSL_V2_SCHEMA_KEYS.regexSplit, `${ctxPath}.regexSplit`);
  }
  const regexSplitErr = validateRegexSplitV2(v);
  if (regexSplitErr) throw new Error(`${ctxPath}.${regexSplitErr}`);
  if (v.mainContentMd !== undefined) {
    if (typeof v.mainContentMd !== 'boolean') throw new Error(`${ctxPath}.mainContentMd: must be a boolean`);
    if (v.mainContentMd && Array.isArray(v.cssHtmlToMd) && v.cssHtmlToMd.length > 0) {
      throw new Error(`${ctxPath}.mainContentMd cannot be combined with cssHtmlToMd`);
    }
  }
  if (v.cssHtmlToMdNoImages !== undefined) {
    if (typeof v.cssHtmlToMdNoImages !== 'boolean') throw new Error(`${ctxPath}.cssHtmlToMdNoImages: must be a boolean`);
    if (v.cssHtmlToMdNoImages && (!Array.isArray(v.cssHtmlToMd) || v.cssHtmlToMd.length === 0)) {
      throw new Error(`${ctxPath}.cssHtmlToMdNoImages requires cssHtmlToMd`);
    }
  }
  if (v.regexExtract?.source !== undefined && !DSL_V2_REGEX_EXTRACT_SOURCES.has(v.regexExtract.source)) {
    throw new Error(`${ctxPath}.regexExtract.source ${JSON.stringify(String(v.regexExtract.source))} must be doc_text_and_img_alts, probe, raw or markup`);
  }
  if (v.caseInsensitive !== undefined) {
    if (typeof v.caseInsensitive !== 'boolean') throw new Error(`${ctxPath}.caseInsensitive: must be a boolean`);
    if (v.caseInsensitive && v.paths === undefined && v.lenOf === undefined) {
      throw new Error(`${ctxPath}.caseInsensitive ${DSL_V2_SMALL_PRIMITIVE_ERRORS.caseInsensitiveVar}`);
    }
  }
  const excludeErr = htmlToMdExcludeErrorV2(v);
  if (excludeErr) throw new Error(`${ctxPath}.${excludeErr}`);
  if (v.lenOf !== undefined) {
    if (typeof v.lenOf !== 'string' || v.lenOf.length === 0 || v.lenOf.length > 256) {
      throw new Error(`${ctxPath}.lenOf: must be a dot-path of 1..256 chars`);
    }
    if (v.paths !== undefined || v.literal !== undefined || v.template !== undefined || v.coalesceVars !== undefined) {
      throw new Error(`${ctxPath}.lenOf: cannot be combined with paths, literal, template or coalesceVars`);
    }
  }
  if (v.dynamicKeyPath !== undefined) assertKeysFn(v.dynamicKeyPath, DSL_V2_SCHEMA_KEYS.dynamicKeyPath, `${ctxPath}.dynamicKeyPath`);
  if (v.nestedSubValues !== undefined) assertKeysFn(v.nestedSubValues, DSL_V2_SCHEMA_KEYS.nestedSubValues, `${ctxPath}.nestedSubValues`);
  if (v.findInArrayLang !== undefined) assertKeysFn(v.findInArrayLang, DSL_V2_SCHEMA_KEYS.findLang, `${ctxPath}.findInArrayLang`);
  if (v.preferWhere !== undefined) {
    if (v.preferWhere === null || typeof v.preferWhere !== 'object' || Array.isArray(v.preferWhere)) {
      throw new Error(`${ctxPath}.preferWhere: must be an object`);
    }
    assertKeysFn(v.preferWhere, DSL_V2_SCHEMA_KEYS.preferWhere, `${ctxPath}.preferWhere`);
    const pw = v.preferWhere;
    for (const bk of ['fallbackFirst', 'fallbackLast']) {
      if (pw[bk] !== undefined && typeof pw[bk] !== 'boolean') {
        throw new Error(`${ctxPath}.preferWhere.${bk}: must be a boolean`);
      }
    }
    if (pw.fallbackFirst === true && ((pw.fallbackEquals !== undefined && pw.fallbackEquals !== '') || pw.fallbackLast === true)) {
      throw new Error(`${ctxPath}.preferWhere: ${DSL_V2_SMALL_PRIMITIVE_ERRORS.preferWhereFallback}`);
    }
    if (pw.when !== undefined) {
      if ((pw.path !== undefined && pw.path !== '') || (pw.equals !== undefined && pw.equals !== '') || (pw.fallbackEquals !== undefined && pw.fallbackEquals !== '')) {
        throw new Error(`${ctxPath}.preferWhere: ${DSL_V2_SMALL_PRIMITIVE_ERRORS.preferWhereWhenConflict}`);
      }
      validateConditionV2(pw.when, `${ctxPath}.preferWhere.when`, assertKeysFn, meta);
    } else if (typeof pw.path !== 'string' || pw.path.trim() === '' || typeof pw.equals !== 'string' || pw.equals === '') {
      throw new Error(`${ctxPath}.preferWhere: ${DSL_V2_SMALL_PRIMITIVE_ERRORS.preferWhereMatcher}`);
    }
  }
  if (v.cssAttr !== undefined) assertKeysFn(v.cssAttr, DSL_V2_SCHEMA_KEYS.cssAttr, `${ctxPath}.cssAttr`);
  if (v.cssAllText !== undefined) assertKeysFn(v.cssAllText, DSL_V2_SCHEMA_KEYS.cssAllText, `${ctxPath}.cssAllText`);
  if (v.cssAllText?.codeFile) throw new Error(`${ctxPath}.cssAllText.codeFile is for selectAll fields only`);
  if (v.regexExtract !== undefined) assertKeysFn(v.regexExtract, DSL_V2_SCHEMA_KEYS.regexExtract, `${ctxPath}.regexExtract`);
  if (v.subFieldsJoin !== undefined) assertKeysFn(v.subFieldsJoin, DSL_V2_SCHEMA_KEYS.subFieldsJoin, `${ctxPath}.subFieldsJoin`);

  if (v.steps !== undefined) {
    validateDslV2StepsList(v.steps, ctxPath, 16, assertKeysFn, meta);
  }
}

function validateDslV2StepsList(steps, ctxPath, maxSteps, assertKeysFn, meta) {
  if (!Array.isArray(steps) || steps.length > maxSteps) {
    throw new Error(`${ctxPath}.steps: must be an array of at most ${maxSteps} steps`);
  }
  for (const [si, st] of steps.entries()) {
    const sPath = `${ctxPath}.steps[${si}]`;
    assertKeysFn(st, DSL_V2_SCHEMA_KEYS.step, sPath);
    if (typeof st.op !== 'string' || !DSL_V2_STEP_OPS.has(st.op)) {
      const hint = formatDidYouMean(st.op, DSL_V2_STEP_OPS);
      const pfx = meta ? formatLocPrefix(meta.fileLabel, sPath, meta.locIndex, 'op', true) : `${sPath}.op`;
      throw new Error(`${pfx}: step op must be one of [${[...DSL_V2_STEP_OPS].join(', ')}] (got "${String(st.op)}")${hint}`);
    }
    const sanitizeReason = validateTextSanitizeStepV2(st);
    if (sanitizeReason) throw new Error(`${sPath}.${sanitizeReason}`);
    const urlQueryReason = validateUrlQueryStepV2(st);
    if (urlQueryReason) throw new Error(`${sPath}.${urlQueryReason}`);
    validateDslV2ScalarStep(st, sPath);
    const aggregateReason = validateAggregateStepV2(st);
    if (aggregateReason) throw new Error(`${sPath}.${aggregateReason}`);
    if (st.op === 'urlSlugTitle') {
      if (st.values !== undefined) {
        if (!Array.isArray(st.values) || st.values.length > 32) {
          throw new Error(`${sPath}.urlSlugTitle.${DSL_V2_SMALL_PRIMITIVE_ERRORS.urlSlugTitleValues}`);
        }
        for (const sv of st.values) {
          if (typeof sv !== 'string' || sv.trim() === '' || utf8ByteLength(sv) > 64) {
            throw new Error(`${sPath}.urlSlugTitle.${DSL_V2_SMALL_PRIMITIVE_ERRORS.urlSlugTitleValues}`);
          }
        }
      }
      if (st.maxChars !== undefined && (!Number.isInteger(st.maxChars) || st.maxChars < 0 || st.maxChars > 32000)) {
        throw new Error(`${sPath}.urlSlugTitle.${DSL_V2_SMALL_PRIMITIVE_ERRORS.urlSlugTitleMaxChars}`);
      }
    }
    const titleReason = validateTitleStepV2(st);
    if (titleReason) throw new Error(`${sPath}.${titleReason}`);
    if (st.map !== undefined && Object.keys(st.map).length > 256) {
      throw new Error(`${sPath}.map: exceeds MaxLookupEntries (256)`);
    }
    if (st.when !== undefined) validateConditionV2(st.when, `${sPath}.when`, assertKeysFn, meta);
    if (st.date !== undefined) assertKeysFn(st.date, DSL_V2_SCHEMA_KEYS.dateFormat, `${sPath}.date`);
    const dateReason = validateDateFormatV2(st.date);
    if (dateReason) throw new Error(`${sPath}.${dateReason}`);
    if (st.currency !== undefined) assertKeysFn(st.currency, DSL_V2_SCHEMA_KEYS.currencyFormat, `${sPath}.currency`);
    if (st.number !== undefined) assertKeysFn(st.number, DSL_V2_SCHEMA_KEYS.numberFormat, `${sPath}.number`);
    if (st.bytes !== undefined) assertKeysFn(st.bytes, DSL_V2_SCHEMA_KEYS.bytesFormat, `${sPath}.bytes`);
    if (st.duration !== undefined) assertKeysFn(st.duration, DSL_V2_SCHEMA_KEYS.durationFormat, `${sPath}.duration`);
    if (st.unit !== undefined) assertKeysFn(st.unit, DSL_V2_SCHEMA_KEYS.unitFormat, `${sPath}.unit`);
  }
}

// PRIMITIVES-RFC P1: `recordTypes` maps a record key to a type string or `{ type, path, paths, steps, sep, keepEmpty, omitEmpty }`,
// or a `type: objects` spec `{ type, path, paths, unwrapField, fields, maxItems, keepEmpty }` whose sub-fields are typed the same way.
// Mirrors dsl.ValidateRecordTypeSpec; internal/extract/dsl/testdata/record_objects_validation_cases.json pins both.
export function validateDslV2RecordTypes(rt, ctxPath, assertKeysFn, meta = null) {
  if (rt === undefined) return;
  if (rt === null || typeof rt !== 'object' || Array.isArray(rt)) {
    throw new Error(`${ctxPath}: must be a map of record key -> type`);
  }
  const keys = Object.keys(rt);
  if (keys.length > 64) throw new Error(`${ctxPath}: at most 64 typed record fields`);
  for (const k of [...keys].sort()) {
    validateDslV2RecordTypeSpec(rt[k], `${ctxPath}.${k}`, 0, assertKeysFn, meta);
  }
}

const utf8ByteLength = (s) => new TextEncoder().encode(s).length;

function validateDslV2RecordTypeSpec(v, p, depth, assertKeysFn, meta = null) {
  const lim = DSL_V2_RECORD_OBJECT_LIMITS;
  const spec = typeof v === 'string' ? { type: v } : v;
  if (spec === null || typeof spec !== 'object' || Array.isArray(spec)) {
    throw new Error(`${p}: must be a type string or { type, path, sep, keepEmpty, omitEmpty, fields, maxItems }`);
  }
  assertKeysFn(spec, DSL_V2_SCHEMA_KEYS.recordType, p);
  if (spec.type !== undefined && !DSL_V2_RECORD_TYPES.has(spec.type)) {
    const hint = formatDidYouMean(spec.type, DSL_V2_RECORD_TYPES);
    throw new Error(`${p}.type: must be one of [${[...DSL_V2_RECORD_TYPES].join(', ')}] (got "${String(spec.type)}")${hint}`);
  }
  if (spec.path !== undefined && (typeof spec.path !== 'string' || spec.path.length > 256)) {
    throw new Error(`${p}.path: must be a string <= 256 chars`);
  }
  const hasPaths = spec.paths !== undefined;
  if (hasPaths) {
    if (!Array.isArray(spec.paths)) throw new Error(`${p}.paths: must be a list`);
    if (spec.path !== undefined && spec.path !== '' && spec.paths.length > 0) {
      throw new Error(`${p}: path and paths are mutually exclusive`);
    }
    if (spec.paths.length > lim.maxPaths) {
      throw new Error(`${p}: paths has ${spec.paths.length} entries (max ${lim.maxPaths})`);
    }
    for (const [pi, cand] of spec.paths.entries()) {
      if (typeof cand !== 'string' || cand.trim() === '' || cand.length > 256) {
        throw new Error(`${p}: paths[${pi}] must be a non-empty string <= 256 chars`);
      }
    }
  }
  const hasAnyPath = Boolean(spec.path) || (Array.isArray(spec.paths) && spec.paths.length > 0);
  if (spec.template !== undefined && (typeof spec.template !== 'string' || spec.template.length > 256)) {
    throw new Error(`${p}.template: must be a string <= 256 chars`);
  }
  const hasTemplate = typeof spec.template === 'string' && spec.template !== '';
  if (hasTemplate && (spec.type === 'objects' || spec.type === 'object' || spec.type === 'map')) {
    throw new Error(`${p}: template is not allowed with type objects or map (or object)`);
  }
  if (spec.steps !== undefined) {
    if (!Array.isArray(spec.steps)) throw new Error(`${p}.steps: must be an array`);
    if (spec.steps.length > lim.maxSteps) {
      throw new Error(`${p}: steps has ${spec.steps.length} entries (max ${lim.maxSteps})`);
    }
    if (spec.steps.length > 0 && (spec.type === 'array' || spec.type === 'objects' || spec.type === 'object')) {
      throw new Error(`${p}: steps is only allowed on scalar record fields`);
    }
    validateDslV2StepsList(spec.steps, p, lim.maxSteps, assertKeysFn, meta);
  }
  if (spec.sep !== undefined && (typeof spec.sep !== 'string' || spec.sep.length > 16)) {
    throw new Error(`${p}.sep: must be a string <= 16 chars`);
  }
  if (spec.keepEmpty !== undefined && typeof spec.keepEmpty !== 'boolean') {
    throw new Error(`${p}.keepEmpty: must be a boolean`);
  }
  if (spec.defaultEmpty !== undefined && typeof spec.defaultEmpty !== 'boolean') {
    throw new Error(`${p}.defaultEmpty: must be a boolean`);
  }
  if (spec.omitEmpty !== undefined && typeof spec.omitEmpty !== 'boolean') {
    throw new Error(`${p}.omitEmpty: must be a boolean`);
  }
  if (spec.keepEmpty === true && spec.omitEmpty === true) {
    throw new Error(`${p}: keepEmpty and omitEmpty are mutually exclusive`);
  }
  if (spec.defaultEmpty === true) {
    if (spec.keepEmpty === true || spec.omitEmpty === true) {
      throw new Error(`${p}: defaultEmpty cannot be combined with keepEmpty or omitEmpty`);
    }
    if (spec.type !== undefined && spec.type !== '' && !['string', 'array', 'objects', 'object', 'map'].includes(spec.type)) {
      throw new Error(`${p}: defaultEmpty is only allowed on string, array, objects or map record fields (or object)`);
    }
  }
  if (spec.preserveNewlines !== undefined && typeof spec.preserveNewlines !== 'boolean') {
    throw new Error(`${p}.preserveNewlines: must be a boolean`);
  }
  if (spec.preserveNewlines === true && spec.type !== undefined && spec.type !== '' && spec.type !== 'string') {
    throw new Error(`${p}: preserveNewlines is only allowed on string record fields`);
  }
  if (spec.preserveNewlines === true && spec.defaultEmpty === true) {
    throw new Error(`${p}: preserveNewlines cannot be combined with defaultEmpty`);
  }
  if (spec.firstOnly !== undefined && typeof spec.firstOnly !== 'boolean') {
    throw new Error(`${p}.firstOnly: must be a boolean`);
  }
  if (spec.firstOnly === true && depth === 0) {
    throw new Error(`${p}: firstOnly is only allowed on objects sub-fields`);
  }
  if (spec.unlessField !== undefined && spec.unlessField !== '') {
    if (typeof spec.unlessField !== 'string' || utf8ByteLength(spec.unlessField) > lim.maxKeyBytes) {
      throw new Error(`${p}: unlessField must be <= ${lim.maxKeyBytes} bytes`);
    }
    if (depth === 0) {
      throw new Error(`${p}: unlessField is only allowed on objects sub-fields`);
    }
  }
  if (depth > 0) {
    if (!hasAnyPath && !hasTemplate && spec.keepEmpty !== true && spec.defaultEmpty !== true) {
      throw new Error(`${p}: objects sub-fields need a path or template`);
    }
    if (spec.omitEmpty === true) {
      throw new Error(`${p}: omitEmpty is not allowed on objects sub-fields (empty sub-fields are omitted unless keepEmpty)`);
    }
  }
  const hasItemVars = spec.itemVars !== undefined && spec.itemVars !== null
    && (typeof spec.itemVars !== 'object' || Array.isArray(spec.itemVars) || Object.keys(spec.itemVars).length > 0);
  if (spec.type !== 'objects' && spec.type !== 'object' && ((spec.whenVar !== undefined && spec.whenVar !== '') || hasItemVars)) {
    throw new Error(`${p}: whenVar and itemVars are only allowed with type objects or object`);
  }
  const hasFields = spec.fields !== undefined && spec.fields !== null
    && (typeof spec.fields !== 'object' || Array.isArray(spec.fields) || Object.keys(spec.fields).length > 0);
  if (spec.inline !== undefined && typeof spec.inline !== 'boolean') {
    throw new Error(`${p}.inline: must be a boolean`);
  }
  if (spec.type !== 'map') {
    if ((spec.keyField !== undefined && spec.keyField !== '')
      || (Array.isArray(spec.valuePaths) && spec.valuePaths.length > 0)
      || (Array.isArray(spec.excludeKeys) && spec.excludeKeys.length > 0)
      || spec.mergePaths === true
      || spec.inline === true) {
      throw new Error(`${p}: keyField, valuePaths, excludeKeys, mergePaths and inline are only allowed with type map`);
    }
  }
  if (spec.type === 'map') {
    if (spec.inline === true && depth > 0) throw new Error(`${p}: inline is not allowed on objects sub-fields`);
    if (spec.inline === true && (spec.keepEmpty === true || spec.omitEmpty === true || spec.defaultEmpty === true)) {
      throw new Error(`${p}: inline cannot be combined with keepEmpty or omitEmpty (or defaultEmpty)`);
    }
    if (!hasAnyPath) throw new Error(`${p}: type map needs a path`);
    if (spec.sep) throw new Error(`${p}: sep is not allowed with type map`);
    if (hasFields) throw new Error(`${p}: fields is only allowed with type objects or object`);
    if (spec.unwrapField !== undefined && spec.unwrapField !== '') throw new Error(`${p}: unwrapField is only allowed with type objects or object`);
    if (spec.maxItems !== undefined && (!Number.isInteger(spec.maxItems) || spec.maxItems < 0 || spec.maxItems > lim.maxMapKeys)) {
      throw new Error(`${p}: maxItems must be 0..${lim.maxMapKeys}`);
    }
    if (spec.keyField !== undefined && spec.keyField !== '') {
      if (typeof spec.keyField !== 'string' || spec.keyField.trim() === '' || spec.keyField.length > 64) {
        throw new Error(`${p}: keyField must be a non-empty string <= 64 chars when set`);
      }
    }
    if (spec.valuePaths !== undefined) {
      if (!Array.isArray(spec.valuePaths)) throw new Error(`${p}.valuePaths: must be a list`);
      if (spec.valuePaths.length > lim.maxPaths) {
        throw new Error(`${p}: valuePaths has ${spec.valuePaths.length} entries (max ${lim.maxPaths})`);
      }
      for (const [vi, vp] of spec.valuePaths.entries()) {
        if (typeof vp !== 'string' || vp.length > 256) {
          throw new Error(`${p}: valuePaths[${vi}] must be <= 256 chars`);
        }
      }
    }
    if (spec.excludeKeys !== undefined) {
      if (!Array.isArray(spec.excludeKeys)) throw new Error(`${p}.excludeKeys: must be a list`);
      if (spec.excludeKeys.length > lim.maxMapExcludeKeys) {
        throw new Error(`${p}: excludeKeys has ${spec.excludeKeys.length} entries (max ${lim.maxMapExcludeKeys})`);
      }
      for (const ek of spec.excludeKeys) {
        if (typeof ek !== 'string' || ek.trim() === '' || utf8ByteLength(ek) > lim.maxKeyBytes) {
          throw new Error(`${p}: excludeKeys entries must be 1..${lim.maxKeyBytes} bytes`);
        }
      }
    }
    if (spec.mergePaths !== undefined && typeof spec.mergePaths !== 'boolean') {
      throw new Error(`${p}.mergePaths: must be a boolean`);
    }
    if (spec.mergePaths === true && (!Array.isArray(spec.paths) || spec.paths.length === 0)) {
      throw new Error(`${p}: mergePaths requires paths`);
    }
    return;
  }
  if (spec.type !== 'objects' && spec.type !== 'object') {
    if (hasFields) throw new Error(`${p}: fields is only allowed with type objects or object`);
    if (spec.maxItems !== undefined && spec.maxItems !== 0) throw new Error(`${p}: maxItems is only allowed with type objects or map`);
    if (spec.unwrapField !== undefined && spec.unwrapField !== '') throw new Error(`${p}: unwrapField is only allowed with type objects or object`);
    return;
  }
  if (spec.type === 'object' && spec.maxItems !== undefined && spec.maxItems !== 0) {
    throw new Error(`${p}: maxItems is only allowed with type objects or map`);
  }
  if (depth >= lim.maxDepth) throw new Error(`${p}: type ${spec.type} nests at most ${lim.maxDepth} levels`);
  if (!hasAnyPath) throw new Error(`${p}: type ${spec.type} needs a path`);
  if (spec.sep) throw new Error(`${p}: sep is not allowed with type ${spec.type}`);
  if (spec.unwrapField !== undefined && spec.unwrapField !== '') {
    if (typeof spec.unwrapField !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]*$/.test(spec.unwrapField) || spec.unwrapField.length > 64) {
      throw new Error(`${p}: unwrapField must be an identifier of at most 64 chars`);
    }
  }
  if (spec.whenVar !== undefined && spec.whenVar !== '') {
    if (typeof spec.whenVar !== 'string' || !/^[A-Za-z_][A-Za-z0-9_]*$/.test(spec.whenVar) || spec.whenVar.length > 64) {
      throw new Error(`${p}: whenVar must be an identifier of at most 64 chars`);
    }
  }
  if (spec.itemVars !== undefined) {
    if (spec.itemVars === null || typeof spec.itemVars !== 'object' || Array.isArray(spec.itemVars)) {
      throw new Error(`${p}.itemVars: must be a map of name -> var`);
    }
    const ivNames = Object.keys(spec.itemVars).sort();
    if (ivNames.length > DSL_V2_EACH_MAX_VARS) {
      throw new Error(`${p}: itemVars allows at most ${DSL_V2_EACH_MAX_VARS} entries`);
    }
    for (const ivName of ivNames) {
      if (!/^[A-Za-z_][A-Za-z0-9_]*$/.test(ivName) || ivName.length > 64 || ivName === '_value') {
        throw new Error(`${p}: itemVars: invalid name ${JSON.stringify(ivName)}`);
      }
      const iv = spec.itemVars[ivName] ?? {};
      if (iv && iv.collectLinks === true) {
        throw new Error(`${p}: itemVars.${ivName}: collectLinks is top-level only`);
      }
      const pageKey = DSL_V2_EACH_PAGE_SCOPED_KEYS.find((key) => hasEachKeyValue(iv, key));
      if (pageKey) {
        throw new Error(`${p}: itemVars.${ivName}: page-scoped selector ${pageKey} is not allowed inside an element scope`);
      }
      const eachReason = validateEachSpecV2(iv, 1);
      if (eachReason) {
        throw new Error(`${p}: itemVars.${ivName}: ${eachReason}`);
      }
      validateDslV2VarBody(iv, `${p}.itemVars.${ivName}`, assertKeysFn, meta);
    }
  }
  const fields = spec.fields;
  if (fields === null || typeof fields !== 'object' || Array.isArray(fields)
    || Object.keys(fields).length === 0 || Object.keys(fields).length > lim.maxFields) {
    throw new Error(`${p}: type ${spec.type} needs 1..${lim.maxFields} fields`);
  }
  if (spec.maxItems !== undefined && (!Number.isInteger(spec.maxItems) || spec.maxItems < 0 || spec.maxItems > lim.maxItems)) {
    throw new Error(`${p}: maxItems must be 0..${lim.maxItems}`);
  }
  for (const fk of Object.keys(fields).sort()) {
    if (fk === '' || utf8ByteLength(fk) > lim.maxKeyBytes) {
      throw new Error(`${p}: fields keys must be 1..${lim.maxKeyBytes} bytes`);
    }
    const sub = typeof fields[fk] === 'string' ? { type: fields[fk] } : fields[fk];
    if (sub && typeof sub === 'object' && !Array.isArray(sub) && sub.unlessField !== undefined && sub.unlessField !== '') {
      if (sub.unlessField === fk) {
        throw new Error(`${p}.fields.${fk}: unlessField cannot reference itself`);
      }
      if (!Object.prototype.hasOwnProperty.call(fields, sub.unlessField)) {
        throw new Error(`${p}.fields.${fk}: unlessField ${JSON.stringify(String(sub.unlessField))} is not a sibling field`);
      }
      const target = typeof fields[sub.unlessField] === 'string' ? { type: fields[sub.unlessField] } : fields[sub.unlessField];
      if (target && typeof target === 'object' && target.unlessField !== undefined && target.unlessField !== '') {
        throw new Error(`${p}.fields.${fk}: unlessField target ${JSON.stringify(String(sub.unlessField))} cannot also declare unlessField`);
      }
    }
    validateDslV2RecordTypeSpec(fields[fk], `${p}.fields.${fk}`, depth + 1, assertKeysFn, meta);
  }
}

function validateDslV2Section(sec, secPath, assertKeysFn, meta) {
  assertKeysFn(sec, DSL_V2_SCHEMA_KEYS.section, secPath);
  validateDslV2RecordTypes(sec.recordTypes, `${secPath}.recordTypes`, assertKeysFn, meta);
  if (sec.limit !== undefined && (!Number.isInteger(sec.limit) || sec.limit < 0 || sec.limit > 2000)) {
    throw new Error(`${secPath}.limit: must be 0..2000`);
  }
  const emptyRecErr = validateSectionEmptyRecordV2(sec);
  if (emptyRecErr) throw new Error(`${secPath}.${emptyRecErr}`);
  const recLimitErr = validateSectionRecordLimitV2(sec);
  if (recLimitErr) throw new Error(`${secPath}.${recLimitErr}`);
  const limitAfterErr = validateLimitAfterRequireV2(sec);
  if (limitAfterErr) throw new Error(`${secPath}.${limitAfterErr}`);
  const rowNumberErr = validateRowNumberVarV2(sec);
  if (rowNumberErr) throw new Error(`${secPath}.${rowNumberErr}`);
  const limitVarErr = validateLimitVarV2(sec);
  if (limitVarErr) throw new Error(`${secPath}.${limitVarErr}`);
  const listStyleErr = validateListStyleV2(sec);
  if (listStyleErr) throw new Error(`${secPath}.${listStyleErr}`);
  if (sec.autoColumns !== undefined) {
    const ac = sec.autoColumns;
    assertKeysFn(ac, DSL_V2_SCHEMA_KEYS.autoColumns, `${secPath}.autoColumns`);
    if (ac?.exclude !== undefined) assertKeysFn(ac.exclude, DSL_V2_SCHEMA_KEYS.autoColumnsExclude, `${secPath}.autoColumns.exclude`);
    if (ac?.fallback !== undefined) {
      assertKeysFn(ac.fallback, DSL_V2_SCHEMA_KEYS.autoColumnsKeySource, `${secPath}.autoColumns.fallback`);
      if (ac.fallback?.exclude !== undefined) {
        assertKeysFn(ac.fallback.exclude, DSL_V2_SCHEMA_KEYS.autoColumnsExclude, `${secPath}.autoColumns.fallback.exclude`);
      }
    }
    if (ac?.records !== undefined) assertKeysFn(ac.records, DSL_V2_SCHEMA_KEYS.autoColumnsRecords, `${secPath}.autoColumns.records`);
    const autoErr = validateSectionAutoColumnsV2(sec);
    if (autoErr) throw new Error(`${secPath}.${autoErr}`);
  }
  if (sec.tableSeparator !== undefined && sec.tableSeparator !== 'compact' && sec.tableSeparator !== 'compactTrailingSpace') {
    throw new Error(`${secPath}.tableSeparator: must be "compact" or "compactTrailingSpace" when set`);
  }
  if (sec.treeComments !== undefined) assertKeysFn(sec.treeComments, DSL_V2_SCHEMA_KEYS.treeComments, `${secPath}.treeComments`);
  if (sec.kvTable !== undefined) assertKeysFn(sec.kvTable, DSL_V2_SCHEMA_KEYS.kvTable, `${secPath}.kvTable`);
  if (sec.objectEntries !== undefined) {
    assertKeysFn(sec.objectEntries, DSL_V2_SCHEMA_KEYS.objectEntries, `${secPath}.objectEntries`);
    const oeErr = validateObjectEntriesV2(sec.objectEntries);
    if (oeErr) throw new Error(`${secPath}.${oeErr}`);
  }
  if (sec.parallelArrays !== undefined) validateParallelArraysV2(sec.parallelArrays, `${secPath}.parallelArrays`, assertKeysFn);
  if (sec.filter !== undefined) validateFilterV2(sec.filter, `${secPath}.filter`, assertKeysFn, meta);
  if (sec.dedupeBy !== undefined) assertKeysFn(sec.dedupeBy, DSL_V2_SCHEMA_KEYS.dedupe, `${secPath}.dedupeBy`);
  for (const [si, sk] of (sec.sort ?? []).entries()) {
    assertKeysFn(sk, DSL_V2_SCHEMA_KEYS.sortKey, `${secPath}.sort[${si}]`);
    if (sk?.when !== undefined) {
      validateConditionV2(sk.when, `${secPath}.sort[${si}].when`, assertKeysFn, meta);
    }
  }
  if (sec.reverse !== undefined && typeof sec.reverse !== 'boolean') {
    throw new Error(`${secPath}.reverse: must be a boolean`);
  }
  const secSortErr = validateSortKeysV2(sec.sort);
  if (secSortErr) throw new Error(`${secPath}.${secSortErr}`);
  if (sec.groupBy !== undefined) {
    assertKeysFn(sec.groupBy, DSL_V2_SCHEMA_KEYS.groupBy, `${secPath}.groupBy`);
    if (sec.groupBy.maxGroups !== undefined && (!Number.isInteger(sec.groupBy.maxGroups) || sec.groupBy.maxGroups < 0 || sec.groupBy.maxGroups > 50)) {
      throw new Error(`${secPath}.groupBy.maxGroups: must be 0..50`);
    }
    if (sec.groupBy.compactHeading !== undefined && typeof sec.groupBy.compactHeading !== 'boolean') {
      throw new Error(`${secPath}.groupBy.compactHeading: must be a boolean`);
    }
  }
  for (const [ivk, ivv] of Object.entries(sec.itemVars ?? {})) {
    if (ivv && ivv.collectLinks === true) {
      throw new Error(`${secPath}.itemVars.${ivk}.collectLinks: only allowed on top-level vars`);
    }
    validateDslV2Var(ivv, `${secPath}.itemVars.${ivk}`, assertKeysFn, meta);
  }
  for (const [ci, col] of (sec.columns ?? []).entries()) {
    assertKeysFn(col, DSL_V2_SCHEMA_KEYS.tableColumn, `${secPath}.columns[${ci}]`);
  }
}

function validateDslV2Emit(emit, ctxPath, assertKeysFn, meta) {
  assertKeysFn(emit, DSL_V2_SCHEMA_KEYS.emit, ctxPath);
  if (emit.headingTemplate !== undefined && (typeof emit.headingTemplate !== 'string'
    || Buffer.byteLength(emit.headingTemplate, 'utf8') > DSL_V2_HEADING_TEMPLATE_MAX_BYTES)) {
    throw new Error(`${ctxPath}.headingTemplate ${DSL_V2_SMALL_PRIMITIVE_ERRORS.headingTemplateLen}`);
  }
  validateDslV2RecordTypes(emit.recordTypes, `${ctxPath}.recordTypes`, assertKeysFn, meta);
  for (const [i, ml] of (emit.metaLine ?? []).entries()) {
    assertKeysFn(ml, DSL_V2_SCHEMA_KEYS.bullet, `${ctxPath}.metaLine[${i}]`);
    if (typeof ml.label === 'string' && /[{}]/.test(ml.label)) {
      throw new Error(`${ctxPath}.metaLine[${i}].label: template variables ({...}) are forbidden in labels`);
    }
  }
  for (const [i, b] of (emit.bullets ?? []).entries()) {
    assertKeysFn(b, DSL_V2_SCHEMA_KEYS.bullet, `${ctxPath}.bullets[${i}]`);
    if (typeof b.label === 'string' && /[{}]/.test(b.label)) {
      throw new Error(`${ctxPath}.bullets[${i}].label: template variables ({...}) are forbidden in labels`);
    }
  }
  for (const [i, kv] of (emit.kvTables ?? []).entries()) {
    assertKeysFn(kv, DSL_V2_SCHEMA_KEYS.kvTable, `${ctxPath}.kvTables[${i}]`);
  }
  for (const [i, sec] of (emit.sections ?? []).entries()) {
    validateDslV2Section(sec, `${ctxPath}.sections[${i}]`, assertKeysFn, meta);
  }
  if (emit.appendCurrentMdDelta !== undefined) {
    assertKeysFn(emit.appendCurrentMdDelta, DSL_V2_SCHEMA_KEYS.appendDelta, `${ctxPath}.appendCurrentMdDelta`);
  }
  if (emit.codeByPath !== undefined) {
    assertKeysFn(emit.codeByPath, DSL_V2_SCHEMA_KEYS.codeByPath, `${ctxPath}.codeByPath`);
  }
  if (emit.pagination !== undefined) {
    assertKeysFn(emit.pagination, DSL_V2_SCHEMA_KEYS.pagination, `${ctxPath}.pagination`);
    const pg = emit.pagination;
    if (pg.pageInfo !== undefined && pg.pageInfo !== null && typeof pg.pageInfo === 'object' && !Array.isArray(pg.pageInfo)) {
      assertKeysFn(pg.pageInfo, DSL_V2_SCHEMA_KEYS.pagePagination, `${ctxPath}.pagination.pageInfo`);
    }
    if (pg.totalVar !== undefined) {
      if (typeof pg.totalVar !== 'string' || pg.totalVar.length === 0 || pg.totalVar.length > 64) {
        throw new Error(`${ctxPath}.pagination.totalVar: must be a var name of 1..64 chars`);
      }
      if (pg.totalPath !== undefined) {
        throw new Error(`${ctxPath}.pagination: totalVar and totalPath are mutually exclusive`);
      }
    }
    if (pg.returnedVar !== undefined && (typeof pg.returnedVar !== 'string' || pg.returnedVar.length === 0 || pg.returnedVar.length > 64)) {
      throw new Error(`${ctxPath}.pagination.returnedVar: must be a var name of 1..64 chars`);
    }
    const pgErr = validatePaginationV2(pg);
    if (pgErr) throw new Error(`${ctxPath}.${pgErr}`);
  }
}

// PRIMITIVES-RFC P2: mirrors dsl.ValidateScalarStep (Go). RE2 syntax itself is only checked by the Go compiler
// (the manifest Go tests compile every pattern); JS rejects obviously unsupported lookaround/backreferences.
function validateDslV2ScalarStep(st, sPath) {
  const L = DSL_V2_SCALAR_LIMITS;
  const isStr = (v) => typeof v === 'string';
  switch (st.op) {
    case 'regex': {
      if (!isStr(st.pattern) || st.pattern.length === 0 || st.pattern.length > L.regexPatternBytes) {
        throw new Error(`${sPath}.pattern: regex pattern must be 1..${L.regexPatternBytes} chars`);
      }
      if (/\(\?[=!<]|\\[1-9]/.test(st.pattern)) {
        throw new Error(`${sPath}.pattern: RE2 has no lookaround or backreferences`);
      }
      if (st.mode !== undefined && !DSL_V2_REGEX_MODES.has(st.mode)) {
        throw new Error(`${sPath}.mode: must be one of [${[...DSL_V2_REGEX_MODES].join(', ')}]`);
      }
      if (st.group !== undefined && (!Number.isInteger(st.group) || st.group < 0 || st.group > 9)) {
        throw new Error(`${sPath}.group: must be an integer 0..9`);
      }
      if (st.to !== undefined && (!isStr(st.to) || st.to.length > L.regexToBytes)) {
        throw new Error(`${sPath}.to: must be a string <= ${L.regexToBytes} chars`);
      }
      if ((st.mode === 'capture' || st.mode === 'findAll') && Number.isInteger(st.group) && st.group > 0) {
        // Count capture groups with the JS engine (RE2 named groups spelled (?P<n>...) are rewritten first);
        // a pattern JS cannot parse is left to the Go compiler.
        let groups = -1;
        try {
          groups = new RegExp(`${st.pattern.replace(/\(\?P</g, '(?<')}|`).exec('').length - 1;
        } catch {
          groups = -1;
        }
        if (groups >= 0 && st.group > groups) {
          throw new Error(`${sPath}.group: ${st.group} out of range 0..${groups}`);
        }
      }
      const E = DSL_V2_SMALL_PRIMITIVE_ERRORS;
      const inRange = (v) => Number.isInteger(v) && v >= 0 && v <= DSL_V2_REGEX_FIND_ALL_MAX;
      if (st.mode === 'findAll') {
        if (st.limit !== undefined && !inRange(st.limit)) throw new Error(`${sPath}.limit: ${E.findAllLimit}`);
        if (st.maxMatches !== undefined && !inRange(st.maxMatches)) throw new Error(`${sPath}.maxMatches: ${E.findAllMaxMatches}`);
        if (st.case !== undefined && st.case !== 'lower' && st.case !== 'upper') throw new Error(`${sPath}.case: ${E.findAllCase}`);
        if (st.dedupe !== undefined && typeof st.dedupe !== 'boolean') throw new Error(`${sPath}.dedupe: must be a boolean`);
      } else if (st.dedupe || st.maxMatches || st.case !== undefined) {
        throw new Error(`${sPath}: ${E.findAllOnly}`);
      }
      break;
    }
    case 'math': {
      if (!DSL_V2_MATH_FNS.has(st.fn)) {
        throw new Error(`${sPath}.fn: must be one of [${[...DSL_V2_MATH_FNS].join(', ')}] (got "${String(st.fn)}")`);
      }
      if (st.args !== undefined && (!Array.isArray(st.args) || st.args.length > L.mathArgs || st.args.some((a) => !isStr(a) || a.length > L.argBytes))) {
        throw new Error(`${sPath}.args: at most ${L.mathArgs} strings of <= ${L.argBytes} chars`);
      }
      if (st.decimals !== undefined && (!Number.isInteger(st.decimals) || st.decimals < 0 || st.decimals > L.mathDecimals)) {
        throw new Error(`${sPath}.decimals: must be 0..${L.mathDecimals}`);
      }
      break;
    }
    case 'joinNonEmpty': {
      if (!Array.isArray(st.values) || st.values.length === 0 || st.values.length > L.joinNonEmptyValues || st.values.some((v) => !isStr(v) || v.length > L.argBytes)) {
        throw new Error(`${sPath}.values: 1..${L.joinNonEmptyValues} strings of <= ${L.argBytes} chars`);
      }
      if (st.sep !== undefined && (!isStr(st.sep) || st.sep.length > L.sepBytes)) {
        throw new Error(`${sPath}.sep: must be a string <= ${L.sepBytes} chars`);
      }
      break;
    }
    case 'toInt':
      if (st.mode !== undefined && st.mode !== '' && !DSL_V2_TO_INT_MODES.has(st.mode)) {
        throw new Error(`${sPath}.toInt.mode must be "strict" or "truncate"`);
      }
      break;
    case 'urlEncode':
    case 'urlDecode':
      if (st.mode !== undefined && !DSL_V2_URL_ESCAPE_MODES.has(st.mode)) {
        throw new Error(`${sPath}.mode: must be one of [${[...DSL_V2_URL_ESCAPE_MODES].join(', ')}]`);
      }
      break;
    case 'checkDigit':
      if (!DSL_V2_CHECK_DIGIT_SCHEMES.has(st.scheme)) {
        throw new Error(`${sPath}.scheme: must be one of [${[...DSL_V2_CHECK_DIGIT_SCHEMES].join(', ')}] (got "${String(st.scheme)}")`);
      }
      if (st.normalize !== undefined) {
        if (!DSL_V2_CHECK_DIGIT_NORMALIZE.has(st.normalize)) {
          throw new Error(`${sPath}.normalize: must be one of [${[...DSL_V2_CHECK_DIGIT_NORMALIZE].join(', ')}]`);
        }
        if (st.scheme !== 'gtin') {
          throw new Error(`${sPath}.normalize: gtin14 requires scheme gtin`);
        }
      }
      break;
    case 'treeText':
      if (st.mode !== undefined && st.mode !== '' && !DSL_V2_TREE_TEXT_MODES.has(st.mode)) {
        throw new Error(`${sPath}.treeText.mode ${JSON.stringify(String(st.mode))} must be editorjs`);
      }
      if (st.textKey !== undefined && (!isStr(st.textKey) || (st.textKey !== '' && st.textKey.trim() === '') || utf8ByteLength(st.textKey) > L.treeTextKeyBytes)) {
        throw new Error(`${sPath}.treeText.textKey must be 1..${L.treeTextKeyBytes} bytes when set`);
      }
      if (st.childrenKey !== undefined && (!isStr(st.childrenKey) || (st.childrenKey !== '' && st.childrenKey.trim() === '') || utf8ByteLength(st.childrenKey) > L.treeTextKeyBytes)) {
        throw new Error(`${sPath}.treeText.childrenKey must be 1..${L.treeTextKeyBytes} bytes when set`);
      }
      if (st.sep !== undefined && (!isStr(st.sep) || utf8ByteLength(st.sep) > L.sepBytes)) {
        throw new Error(`${sPath}.treeText.sep must be <= ${L.sepBytes} bytes`);
      }
      if (st.maxDepth !== undefined && (!Number.isInteger(st.maxDepth) || st.maxDepth < 0 || st.maxDepth > L.treeTextDepth)) {
        throw new Error(`${sPath}.treeText.maxDepth must be 0..${L.treeTextDepth}`);
      }
      break;
    default:
      break;
  }
  if (st.op !== 'treeText' && ((st.textKey !== undefined && st.textKey !== '') || (st.childrenKey !== undefined && st.childrenKey !== ''))) {
    throw new Error(`${sPath}.${st.op}: textKey and childrenKey are only valid on treeText`);
  }
  if (st.op !== 'checkDigit' && (st.scheme !== undefined || st.normalize !== undefined)) {
    throw new Error(`${sPath}: scheme and normalize are only valid on checkDigit`);
  }
  if (st.op !== 'regex' && (st.dedupe || st.maxMatches)) {
    throw new Error(`${sPath}: ${DSL_V2_SMALL_PRIMITIVE_ERRORS.findAllOnly}`);
  }
}

/**
 * Validates route-level `uses`, `params`, and `justification` against disk layout and registered legacy/engine modes.
 */
export function validateRouteUsesSpec({
  uses,
  params,
  justification,
  isHtml,
  twinKind,
  ctxPath,
  validHtmlModes,
  repoRoot,
  manifestCategory,
  manifestId,
  meta,
}) {
  const m = VALID_USES_RE.exec(String(uses ?? ''));
  if (!m || (m[1] !== 'legacy' && /[A-Z:]/.test(m[2]))) {
    const pfx = meta ? formatLocPrefix(meta.fileLabel, ctxPath, meta.locIndex, 'uses') : `${ctxPath}.uses`;
    throw new Error(
      `${pfx}: invalid uses "${String(uses)}" — must match ^(?:legacy/[a-z0-9][a-zA-Z0-9_.:-]{0,95}|(?:shared|engines|self)/[a-z0-9][a-z0-9_.-]{0,95})$`,
    );
  }
  const [, prefix, targetName] = m;

  if (params !== undefined) {
    if (!params || typeof params !== 'object' || Array.isArray(params)) {
      throw new Error(`${ctxPath}.params: must be string map`);
    }
    const entries = Object.entries(params);
    if (entries.length > 16) throw new Error(`${ctxPath}.params: exceeds 16 entries`);
    for (const [pk, pv] of entries) {
      if (!isAsciiPrintableStr(pk) || pk.length > 64 || typeof pv !== 'string' || pv.length > 512) {
        throw new Error(`${ctxPath}.params["${pk}"]: must be printable ASCII string (key <= 64, val <= 512)`);
      }
    }
  }

  if (justification !== undefined && (typeof justification !== 'string' || !isAsciiPrintableStr(justification.trim()) || justification.length > 512)) {
    throw new Error(`${ctxPath}.justification: must be a non-empty printable ASCII string <= 512 chars`);
  }

  if (prefix === 'legacy') {
    if (isHtml) {
      let modeCand = targetName;
      if (targetName.startsWith('htmlMode:')) {
        modeCand = targetName.slice('htmlMode:'.length);
      } else if (targetName.includes(':')) {
        throw new Error(`${ctxPath}.uses: unsupported legacy HTML kind in "${uses}" (expected legacy/<html_mode>)`);
      }
      if (PURE_DATA_HTML_MODES.has(modeCand)) {
        throw new Error(`${ctxPath}.uses: pure-data HTML mode "${modeCand}" must be set via mode: "${modeCand}" rather than uses`);
      }
      if (!validHtmlModes.has(modeCand) && !VALID_UNIVERSAL_ENGINES.has(modeCand)) {
        const hint = formatDidYouMean(modeCand, [...validHtmlModes].filter((x) => !PURE_DATA_HTML_MODES.has(x)));
        throw new Error(`${ctxPath}.uses: unknown legacy HTML formatter mode "${modeCand}" in "${uses}"${hint}`);
      }
      return;
    }

    // Twin legacy resolution
    if (targetName.includes(':')) {
      const [kindPart, modePart] = targetName.split(':', 2);
      if (kindPart === 'commerceMode') {
        if (!VALID_COMMERCE_MODES.has(modePart)) {
          throw new Error(`${ctxPath}.uses: unknown legacy commerceMode "${modePart}"${formatDidYouMean(modePart, VALID_COMMERCE_MODES)}`);
        }
        return;
      }
      if (kindPart === 'jsonMode') {
        if (!VALID_JSON_MODES.has(modePart)) {
          throw new Error(`${ctxPath}.uses: unknown legacy jsonMode "${modePart}"${formatDidYouMean(modePart, VALID_JSON_MODES)}`);
        }
        return;
      }
      if (kindPart === 'textMode') {
        if (!VALID_TEXT_MODES.has(modePart)) {
          throw new Error(`${ctxPath}.uses: unknown legacy textMode "${modePart}"${formatDidYouMean(modePart, VALID_TEXT_MODES)}`);
        }
        return;
      }
      throw new Error(`${ctxPath}.uses: unsupported legacy kind "${kindPart}" in "${uses}"`);
    }

    const allTwinModes = new Set([...VALID_COMMERCE_MODES, ...VALID_JSON_MODES, ...VALID_TEXT_MODES]);
    if (!allTwinModes.has(targetName)) {
      throw new Error(`${ctxPath}.uses: unknown legacy twin formatter mode "${targetName}" in "${uses}"${formatDidYouMean(targetName, allTwinModes)}`);
    }
    return;
  }

  // Non-legacy (`shared/...`, `engines/...`, `self/...`) requires non-empty justification
  if (typeof justification !== 'string' || !justification.trim()) {
    throw new Error(`${ctxPath}.uses: "${uses}" requires a non-empty justification explaining why DSL v2 cannot express it`);
  }

  if (repoRoot) {
    if (prefix === 'shared') {
      const fmtName = targetName.split(':')[0];
      const sharedDir = join(repoRoot, 'internal', 'extract', 'formatters', fmtName);
      if (!existsSync(sharedDir)) {
        throw new Error(`${ctxPath}.uses: shared formatter directory "internal/extract/formatters/${fmtName}" does not exist on disk`);
      }
    } else if (prefix === 'engines') {
      const engName = targetName.split(':')[0];
      const engineDir = join(repoRoot, 'internal', 'extract', 'engines', engName);
      if (!existsSync(engineDir) && !VALID_UNIVERSAL_ENGINES.has(engName)) {
        throw new Error(
          `${ctxPath}.uses: engine "${engName}" neither exists at "internal/extract/engines/${engName}" nor matches a registered universal engine`,
        );
      }
    } else if (prefix === 'self' && manifestCategory && manifestId) {
      const selfFile = join(repoRoot, 'internal', 'extract', 'adapters', manifestCategory, manifestId, 'formatter.go');
      // Only enforce formatter.go existence when the adapter directory itself exists on disk
      const selfDir = join(repoRoot, 'internal', 'extract', 'adapters', manifestCategory, manifestId);
      if (existsSync(selfDir) && !existsSync(selfFile)) {
        throw new Error(
          `${ctxPath}.uses: "${uses}" requires "internal/extract/adapters/${manifestCategory}/${manifestId}/formatter.go" on disk`,
        );
      }
    }
  }
}

/**
 * Loads Go entry-point metadata from `docs/adapters/INVENTORY.json` indexed by `${kind}:${mode}` and `${mode}`.
 */
export function loadInventoryIndex(repoRoot) {
  const byKey = new Map();
  const byMode = new Map();
  if (!repoRoot) return { byKey, byMode };
  const invPath = join(repoRoot, 'docs', 'adapters', 'INVENTORY.json');
  if (!existsSync(invPath)) return { byKey, byMode };
  let parsed;
  try {
    parsed = JSON.parse(readFileSync(invPath, 'utf8'));
  } catch {
    // Ignore unreadable inventory in minimal environments
    return { byKey, byMode };
  }
  // INVENTORY.json no longer stores line spans; Go supplies them for README `#Lstart-Lend` links.
  const spans = loadGoEntrySpans(repoRoot);
  for (const ep of parsed.entryPoints ?? []) {
    const span = spans.get(ep.id);
    if (span) Object.assign(ep, { startLine: span.startLine, endLine: span.endLine });
    byKey.set(ep.id, ep);
    if (!byMode.has(ep.mode)) byMode.set(ep.mode, ep);
  }
  return { byKey, byMode };
}

function summarizeMatchPatternForReadme(match) {
  if (!match || typeof match !== 'object') return '`*`';
  if (Array.isArray(match.anyOf) && match.anyOf.length > 0) {
    return match.anyOf.map((m) => summarizeMatchPatternForReadme(m)).join(' \\| ');
  }
  const parts = [];
  if (Array.isArray(match.hosts) && match.hosts.length > 0) {
    parts.push(`hosts: \`${match.hosts.join(', ')}\``);
  }
  if (match.hostSubdomain?.suffix) {
    parts.push(`host: \`*${match.hostSubdomain.suffix}\``);
  }
  if (match.pathPrefix) parts.push(`prefix: \`${match.pathPrefix}\``);
  if (Array.isArray(match.pathEquals) && match.pathEquals.length > 0) {
    parts.push(`equals: \`${match.pathEquals.join(', ')}\``);
  }
  if (Array.isArray(match.pathSegments) && match.pathSegments.length > 0) {
    const segStr = match.pathSegments
      .map((s) => (typeof s === 'string' ? s : `{${s.param}${s.greedy ? '...' : s.optional ? '?' : ''}}`))
      .join('/');
    parts.push(`\`/${segStr}\``);
  }
  if (match.splitOnSegment?.delimiter) {
    parts.push(`split: \`${match.splitOnSegment.delimiter}\``);
  }
  if (match.scanSegment?.param) {
    parts.push(`scan: \`{${match.scanSegment.param}}\``);
  }
  if (Array.isArray(match.queryParams) && match.queryParams.length > 0) {
    const qNames = match.queryParams.map((q) => q.name || (q.names ?? [])[0] || q.param).join(', ');
    parts.push(`query: \`${qNames}\``);
  }
  return parts.length > 0 ? parts.join(', ') : '`*`';
}

function resolveInventoryEntryForRoute(stage, route, invIndex) {
  const uses = typeof route.uses === 'string' ? route.uses.trim() : '';
  if (uses.startsWith('legacy/')) {
    const raw = uses.slice('legacy/'.length);
    if (raw.includes(':')) {
      return invIndex.byKey.get(raw) ?? null;
    }
    if (stage === 'html') {
      return invIndex.byKey.get(`htmlMode:${raw}`) ?? invIndex.byMode.get(raw) ?? null;
    }
    if (raw === 'web_compat_json') {
      const k = route.twin?.kind === 'text' ? 'textMode:web_compat_json' : 'jsonMode:web_compat_json';
      return invIndex.byKey.get(k) ?? null;
    }
    return (
      invIndex.byKey.get(`commerceMode:${raw}`) ??
      invIndex.byKey.get(`jsonMode:${raw}`) ??
      invIndex.byKey.get(`textMode:${raw}`) ??
      invIndex.byMode.get(raw) ??
      null
    );
  }
  if (stage === 'twin' && route.extract) {
    if (route.extract.commerceMode) return invIndex.byKey.get(`commerceMode:${route.extract.commerceMode}`) ?? null;
    if (route.extract.jsonMode) return invIndex.byKey.get(`jsonMode:${route.extract.jsonMode}`) ?? null;
    if (route.extract.textMode) return invIndex.byKey.get(`textMode:${route.extract.textMode}`) ?? null;
    if (route.extract.icimsPortal) return invIndex.byKey.get('textMode:icimsPortal') ?? null;
  }
  if (stage === 'html' && route.mode && !PURE_DATA_HTML_MODES.has(route.mode)) {
    return invIndex.byKey.get(`htmlMode:${route.mode}`) ?? null;
  }
  return null;
}

/**
 * Deterministically renders `internal/extract/adapters/<category>/<id>/README.md`.
 */
export function renderAdapterReadme(manifest, { repoRoot, invIndex = null } = {}) {
  const resolvedInv = invIndex ?? loadInventoryIndex(repoRoot);
  const adapterRelDir = `internal/extract/adapters/${manifest.category}/${manifest.id}`;

  const twinRoutes =
    Array.isArray(manifest.routes) && manifest.routes.length > 0
      ? manifest.routes
      : manifest.match && manifest.twin
        ? [
            {
              match: manifest.match,
              twin: manifest.twin,
              ...(manifest.extract ? { extract: manifest.extract } : {}),
              ...(manifest.dslV2 ? { dslV2: manifest.dslV2 } : {}),
              ...(manifest.uses ? { uses: manifest.uses } : {}),
              ...(manifest.params ? { params: manifest.params } : {}),
              ...(manifest.justification ? { justification: manifest.justification } : {}),
            },
          ]
        : [];
  const htmlRoutes = Array.isArray(manifest.htmlRoutes) ? manifest.htmlRoutes : [];

  const routeRows = [];
  let hasGoRoute = false;

  twinRoutes.forEach((r, idx) => {
    const routeId = r.twin?.id || (twinRoutes.length === 1 ? manifest.id : `${manifest.id}#twin-${idx}`);
    const matchDesc = summarizeMatchPatternForReadme(r.match);
    const ep = resolveInventoryEntryForRoute('twin', r, resolvedInv);
    const isGo = Boolean(
      r.uses ||
        r.extract?.commerceMode ||
        r.extract?.jsonMode ||
        r.extract?.textMode ||
        r.extract?.icimsPortal,
    );
    if (isGo) hasGoRoute = true;

    let implCell;
    let notesCell = '-';
    if (!isGo) {
      const ver = r.dslV2 || manifest.dsl === 2 ? 'DSL v2' : 'DSL v1';
      // PRIMITIVES-RFC P35: a route without extract / dslV2 / uses runs the manifest's shared dslV2.
      const shared = !r.dslV2 && !r.extract && manifest.dslV2 && !manifest.match ? ', shared `dslV2`' : '';
      implCell = `Pure Data (\`${ver}\`${shared}, \`${r.twin?.kind ?? 'json'}\` twin)`;
    } else {
      const usesLabel =
        r.uses ||
        `legacy/${r.extract?.commerceMode || r.extract?.jsonMode || r.extract?.textMode || 'icimsPortal'}`;
      if (ep?.file && ep?.startLine) {
        const relTarget = posix.relative(adapterRelDir, ep.file.replace(/\\/g, '/'));
        const shortFn = String(ep.function ?? usesLabel).split('.').pop();
        implCell = `\`${usesLabel}\` ([${shortFn}](${relTarget}#L${ep.startLine}-L${ep.endLine || ep.startLine}))`;
      } else {
        implCell = `\`${usesLabel}\``;
      }
      const notes = [];
      if (ep?.expressibility && (ep.expressibility === 'already-expressible' || ep.expressibility.startsWith('needs-primitive:'))) {
        notes.push(`Migrate me: \`${ep.expressibility}\``);
      } else if (ep?.expressibility) {
        notes.push(`\`${ep.expressibility}\``);
      }
      if (r.justification) notes.push(r.justification);
      if (notes.length > 0) notesCell = notes.join(' — ');
    }
    routeRows.push(`| \`twin\` | \`${routeId}\` | ${matchDesc} | ${implCell} | ${notesCell} |`);
  });

  htmlRoutes.forEach((hr, idx) => {
    const routeId = hr.id || (htmlRoutes.length === 1 ? manifest.id : `${manifest.id}#html-${idx}`);
    const matchDesc = summarizeMatchPatternForReadme(hr.match);
    const ep = resolveInventoryEntryForRoute('html', hr, resolvedInv);
    const isPure = !hr.uses && PURE_DATA_HTML_MODES.has(hr.mode) && !(hr.mode === 'embedded_json' && (hr.extract?.commerceMode || hr.extract?.jsonMode || hr.extract?.textMode || hr.extract?.icimsPortal));
    if (!isPure) hasGoRoute = true;

    let implCell;
    let notesCell = '-';
    if (isPure) {
      const ver = hr.mode === 'dsl_v2' || hr.dslV2 || manifest.dsl === 2 ? 'DSL v2' : `DSL v1 \`${hr.mode}\``;
      implCell = `Pure Data (${ver})`;
    } else {
      const usesLabel = hr.uses || `legacy/${hr.mode}`;
      if (ep?.file && ep?.startLine) {
        const relTarget = posix.relative(adapterRelDir, ep.file.replace(/\\/g, '/'));
        const shortFn = String(ep.function ?? usesLabel).split('.').pop();
        implCell = `\`${usesLabel}\` ([${shortFn}](${relTarget}#L${ep.startLine}-L${ep.endLine || ep.startLine}))`;
      } else {
        implCell = `\`${usesLabel}\``;
      }
      const notes = [];
      if (ep?.expressibility && (ep.expressibility === 'already-expressible' || ep.expressibility.startsWith('needs-primitive:'))) {
        notes.push(`Migrate me: \`${ep.expressibility}\``);
      } else if (ep?.expressibility) {
        notes.push(`\`${ep.expressibility}\``);
      }
      if (hr.justification) notes.push(hr.justification);
      if (notes.length > 0) notesCell = notes.join(' — ');
    }
    routeRows.push(`| \`html\` | \`${routeId}\` | ${matchDesc} | ${implCell} | ${notesCell} |`);
  });

  const tierBadge = hasGoRoute ? 'Go-Backed' : 'Pure Data (YAML DSL)';
  const authMode = manifest.auth_mode || 'pub';

  const fixtureItems = [];
  if (repoRoot) {
    const colocatedFixturesDir = join(repoRoot, 'internal', 'extract', 'adapters', manifest.category, manifest.id, 'fixtures');
    if (existsSync(colocatedFixturesDir)) {
      for (const f of readdirSync(colocatedFixturesDir).filter((n) => n.endsWith('.json')).sort((a, b) => a.localeCompare(b))) {
        fixtureItems.push(`- [\`fixtures/${f}\`](./fixtures/${f})`);
      }
    }
    const legacyFixture = join(repoRoot, 'hub', 'test', 'fixtures', 'adapters', `${manifest.id}.json`);
    if (fixtureItems.length === 0 && existsSync(legacyFixture)) {
      const relLegacy = posix.relative(adapterRelDir, `hub/test/fixtures/adapters/${manifest.id}.json`);
      fixtureItems.push(`- [\`hub/test/fixtures/adapters/${manifest.id}.json\`](${relLegacy})`);
    }
  }

  const lines = [
    '<!-- GENERATED BY npm run adapter:compile — DO NOT EDIT MANUALLY -->',
    `# ${manifest.name} (\`${manifest.id}\`)`,
    '',
    manifest.description,
    '',
    `- **ID:** \`${manifest.id}\``,
    `- **Category:** \`${manifest.category}\``,
    `- **Tier:** **${tierBadge}**`,
    `- **Auth Mode:** \`${authMode}\``,
    ...(manifest.universalEngine ? ['- **Universal Engine:** `true`'] : []),
    `- **Domains:** ${manifest.domains.map((d) => `\`${d}\``).join(', ')}`,
    '',
    '## Example URLs',
    '',
    ...manifest.exampleUrls.map((u) => `- \`${u}\``),
    '',
    '## Routes',
    '',
    '| Stage | Route ID | Match | Implementation | Notes |',
    '|---|---|---|---|---|',
    ...(routeRows.length > 0 ? routeRows : ['| `-` | `-` | `-` | Catalog / metadata only | - |']),
    '',
    '## Fixtures & Testing',
    '',
    ...(fixtureItems.length > 0 ? fixtureItems : ['- *(No recorded fixtures yet — record one with `--record` below)*']),
    '',
    '```bash',
    `npm --prefix hub run adapter:test -- ${manifest.id}`,
    `./edgefetch adapter-where ${manifest.exampleUrls[0]}`,
    '```',
    '',
  ];

  return lines.join('\n');
}

/**
 * Generates the deterministic Draft 2020-12 JSON Schema for `docs/adapters/adapter.schema.json`.
 */
export function generateAdapterSchemaObject({
  validCategories,
  validAuthModes,
  validCatalogPlatforms,
  validHtmlModes,
  schemaKeys,
  repoRoot,
}) {
  const propsFromSet = (keySet, overrides = {}) => {
    const out = {};
    for (const k of [...keySet].sort((a, b) => a.localeCompare(b))) {
      out[k] = overrides[k] ?? {};
    }
    return out;
  };

  const nonLegacySharedAndEngines = new Set();
  for (const eng of VALID_UNIVERSAL_ENGINES) {
    nonLegacySharedAndEngines.add(`engines/${eng}`);
  }
  if (repoRoot) {
    const fmtRoot = join(repoRoot, 'internal', 'extract', 'formatters');
    if (existsSync(fmtRoot)) {
      for (const ent of readdirSync(fmtRoot, { withFileTypes: true })) {
        if (ent.isDirectory()) nonLegacySharedAndEngines.add(`shared/${ent.name}`);
      }
    }
    const engRoot = join(repoRoot, 'internal', 'extract', 'engines');
    if (existsSync(engRoot)) {
      for (const ent of readdirSync(engRoot, { withFileTypes: true })) {
        if (ent.isDirectory()) nonLegacySharedAndEngines.add(`engines/${ent.name}`);
      }
    }
  }

  const twinUsesSet = new Set(nonLegacySharedAndEngines);
  for (const m of VALID_COMMERCE_MODES) {
    twinUsesSet.add(`legacy/${m}`);
    twinUsesSet.add(`legacy/commerceMode:${m}`);
  }
  for (const m of VALID_JSON_MODES) {
    twinUsesSet.add(`legacy/${m}`);
    twinUsesSet.add(`legacy/jsonMode:${m}`);
  }
  for (const m of VALID_TEXT_MODES) {
    twinUsesSet.add(`legacy/${m}`);
    twinUsesSet.add(`legacy/textMode:${m}`);
  }

  const htmlUsesSet = new Set(nonLegacySharedAndEngines);
  for (const m of new Set([...validHtmlModes, ...VALID_UNIVERSAL_ENGINES])) {
    if (PURE_DATA_HTML_MODES.has(m)) continue;
    htmlUsesSet.add(`legacy/${m}`);
    htmlUsesSet.add(`legacy/htmlMode:${m}`);
  }

  const sortedTwinUses = [...twinUsesSet].sort((a, b) => a.localeCompare(b));
  const sortedHtmlUses = [...htmlUsesSet].sort((a, b) => a.localeCompare(b));
  const sortedAllUses = [...new Set([...sortedTwinUses, ...sortedHtmlUses])].sort((a, b) => a.localeCompare(b));
  const selfUsesBranch = { type: 'string', pattern: '^self/[a-z0-9][a-z0-9_.-]{0,95}$' };
  const nonLegacyUsesIfThen = {
    if: {
      required: ['uses'],
      properties: { uses: { type: 'string', pattern: '^(shared|engines|self)/' } },
    },
    then: {
      required: ['justification'],
    },
  };
  const nonEmptyRoutes = { required: ['routes'], properties: { routes: { minItems: 1 } } };
  const nonEmptyHtmlRoutes = { required: ['htmlRoutes'], properties: { htmlRoutes: { minItems: 1 } } };
  const nonEmptyAnyRoutes = { anyOf: [nonEmptyRoutes, nonEmptyHtmlRoutes] };
  const routeWithoutImpl = {
    not: { anyOf: [{ required: ['extract'] }, { required: ['dslV2'] }, { required: ['uses'] }] },
  };
  const htmlRouteWithoutSpec = {
    required: ['mode'],
    properties: { mode: { const: 'dsl_v2' } },
    not: { anyOf: [{ required: ['dslV2'] }, { required: ['uses'] }] },
  };
  const twinImplExactlyOneOf = [
    {
      required: ['extract'],
      not: { anyOf: [{ required: ['dslV2'] }, { required: ['uses'] }] },
    },
    {
      required: ['dslV2'],
      not: { anyOf: [{ required: ['extract'] }, { required: ['uses'] }] },
    },
    {
      required: ['uses'],
      not: { anyOf: [{ required: ['extract'] }, { required: ['dslV2'] }] },
    },
  ];

  return {
    $schema: 'https://json-schema.org/draft/2020-12/schema',
    $id: 'https://edgefetch.dev/schemas/adapter.schema.json',
    title: 'EdgeFetch Declarative Site Adapter Manifest',
    description:
      'Schema for EdgeFetch declarative site adapter manifests (`internal/extract/adapters/<category>/<id>/adapter.yaml` and `internal/extract/manifests/*.yaml`). Supports DSL v1, bounded 3-stage DSL v2 (`dsl: 2`), and explicit route-level Go formatter `uses:` references.',
    type: 'object',
    additionalProperties: false,
    required: ['id', 'name', 'category', 'description', 'domains', 'exampleUrls'],
    properties: propsFromSet(schemaKeys.manifest, {
      id: {
        type: 'string',
        pattern: '^[a-z0-9][a-z0-9_-]{0,63}$',
        description: 'Unique lowercase kebab-case adapter identifier.',
      },
      name: {
        type: 'string',
        minLength: 2,
        description: 'Human-readable site or platform title.',
      },
      category: {
        type: 'string',
        enum: [...validCategories].sort((a, b) => a.localeCompare(b)),
        description: 'Adapter category directory.',
      },
      description: {
        type: 'string',
        minLength: 10,
        description: 'Concise summary of what structured data this adapter extracts.',
      },
      domains: {
        type: 'array',
        minItems: 1,
        items: { type: 'string', minLength: 1 },
        description: 'Exact public hostnames or allowlisted platform wildcards claimed by this adapter.',
      },
      universalEngine: { type: 'boolean' },
      hashRoutes: { type: 'boolean' },
      completeOutput: { type: 'boolean' },
      exampleUrls: {
        type: 'array',
        minItems: 1,
        items: { type: 'string', pattern: '^https://' },
        description: 'Representative public https:// URLs exercised by adapter:test.',
      },
      auth_mode: {
        type: 'string',
        enum: [...validAuthModes].sort((a, b) => a.localeCompare(b)),
      },
      requires_page_key_opt_in: { type: 'boolean' },
      user_agent_profile: { type: 'string', maxLength: 128 },
      min_interval_ms: { type: 'integer', minimum: 0, maximum: 604800000 },
      max_cache_ttl_ms: { type: 'integer', minimum: 0, maximum: 604800000 },
      max_concurrent: { type: 'integer', minimum: 0, maximum: 100 },
      strict_robots: { type: 'boolean' },
      detect_only: { $ref: '#/$defs/DetectOnlySpec' },
      dsl: {
        type: 'integer',
        enum: [1, 2],
        description: 'Adapter DSL version (`1` legacy default, `2` bounded 3-stage DSL v2).',
      },
      dslV2: { $ref: '#/$defs/DslV2Spec' },
      uses: { $ref: '#/$defs/TwinRouteUsesRef' },
      params: { $ref: '#/$defs/RouteUsesParams' },
      justification: {
        type: 'string',
        minLength: 1,
        maxLength: 512,
        pattern: '^[ -~]*[!-~][ -~]*$',
        description: 'Required justification for non-legacy Go formatters (`self/...`, `shared/...`, `engines/...`).',
      },
      match: { $ref: '#/$defs/MatchSpec' },
      twin: { $ref: '#/$defs/TwinSpec' },
      extract: { $ref: '#/$defs/ExtractSpecV1' },
      routes: {
        type: 'array',
        items: { $ref: '#/$defs/RouteSpec' },
      },
      htmlRoutes: {
        type: 'array',
        items: { $ref: '#/$defs/HtmlRouteSpec' },
      },
      catalog: { $ref: '#/$defs/CatalogSpec' },
    }),
    allOf: [
      {
        anyOf: [
          { required: ['match', 'twin'] },
          { required: ['routes'], properties: { routes: { minItems: 1 } } },
          { required: ['htmlRoutes'], properties: { htmlRoutes: { minItems: 1 } } },
          { required: ['catalog'] },
          { required: ['detect_only'] },
        ],
      },
      {
        // A top-level dslV2 next to routes[] / htmlRoutes[] is the shared spec (PRIMITIVES-RFC P35), not the shorthand.
        if: {
          anyOf: [
            { required: ['match'] },
            { required: ['twin'] },
            { required: ['extract'] },
            { required: ['dslV2'], not: nonEmptyAnyRoutes },
            { required: ['uses'] },
            { required: ['params'] },
            { required: ['justification'] },
          ],
        },
        then: {
          required: ['match', 'twin'],
          not: nonEmptyRoutes,
          oneOf: twinImplExactlyOneOf,
        },
      },
      {
        // Shared route spec (P35): it needs dsl: 2, and at least one route or htmlRoute must inherit it.
        if: {
          required: ['dslV2'],
          anyOf: [nonEmptyRoutes, nonEmptyHtmlRoutes],
          not: { anyOf: [{ required: ['match'] }, { required: ['twin'] }] },
        },
        then: {
          required: ['dsl'],
          properties: { dsl: { const: 2 } },
          anyOf: [
            { required: ['routes'], properties: { routes: { contains: routeWithoutImpl } } },
            { required: ['htmlRoutes'], properties: { htmlRoutes: { contains: htmlRouteWithoutSpec } } },
          ],
        },
      },
      {
        // A route without extract / dslV2 / uses only exists to inherit the shared spec.
        if: { required: ['routes'], properties: { routes: { contains: routeWithoutImpl } } },
        then: { required: ['dslV2'] },
      },
      {
        // An htmlRoute with mode: "dsl_v2" and no inline dslV2 only exists to inherit the shared spec.
        if: { required: ['htmlRoutes'], properties: { htmlRoutes: { contains: htmlRouteWithoutSpec } } },
        then: { required: ['dslV2'] },
      },
      nonLegacyUsesIfThen,
    ],
    $defs: {
      RouteUsesRef: {
        type: 'string',
        pattern: '^(shared|engines|self|legacy)/[a-z0-9][a-zA-Z0-9_.:-]{0,95}$',
        oneOf: [{ enum: sortedAllUses }, selfUsesBranch],
        description:
          'Single-source-of-truth Go formatter reference (`shared/<pkg>`, `engines/<pkg>`, `self/<fn>`, or `legacy/<mode>`). Mutually exclusive with `extract`, `dslV2`, and HTML `mode`.',
      },
      TwinRouteUsesRef: {
        $ref: '#/$defs/RouteUsesRef',
        oneOf: [{ enum: sortedTwinUses }, selfUsesBranch],
      },
      HtmlRouteUsesRef: {
        $ref: '#/$defs/RouteUsesRef',
        oneOf: [{ enum: sortedHtmlUses }, selfUsesBranch],
      },
      RouteUsesParams: {
        type: 'object',
        maxProperties: 16,
        additionalProperties: { type: 'string', maxLength: 512 },
      },
      Charset: {
        type: 'string',
        enum: [...VALID_CHARSETS].sort((a, b) => a.localeCompare(b)),
      },
      ParamTransform: {
        type: 'string',
        enum: [...VALID_PARAM_TRANSFORMS].sort((a, b) => a.localeCompare(b)),
      },
      DetectOnlySpec: {
        type: 'object',
        additionalProperties: false,
        properties: propsFromSet(schemaKeys.detectOnly, {
          official_api: { type: 'string' },
          recommended_mcp: { type: 'string' },
          handoff_adapter: { type: 'string' },
          allow_json_ld_fallback: { type: 'boolean' },
          reason: { type: 'string' },
          guidance: { type: 'string' },
        }),
      },
      CatalogSpec: {
        type: 'object',
        additionalProperties: false,
        required: ['platform'],
        properties: propsFromSet(schemaKeys.catalog, {
          platform: {
            type: 'string',
            enum: [...validCatalogPlatforms].sort((a, b) => a.localeCompare(b)),
          },
          pauseMs: { type: 'integer', minimum: 0 },
          pageCap: { type: 'integer', minimum: 1 },
          firstPageTemplate: { type: 'string' },
          collectionPageTemplate: { type: 'string' },
          perPage: { type: 'integer', minimum: 1 },
          maxVariantsPerProduct: { type: 'integer', minimum: 1 },
          maxImagesPerProduct: { type: 'integer', minimum: 1 },
        }),
      },
      MatchSpec: {
        type: 'object',
        additionalProperties: false,
        properties: propsFromSet(schemaKeys.match, {
          anyOf: { type: 'array', items: { $ref: '#/$defs/MatchSpec' } },
          hosts: { type: 'array', items: { type: 'string' } },
          excludeHosts: { type: 'array', items: { type: 'string' } },
          socrataHost: { type: 'boolean' },
          hostSubdomain: {
            type: 'object',
            additionalProperties: false,
            required: ['suffix', 'param'],
            properties: propsFromSet(schemaKeys.hostSubdomain, {
              suffix: { type: 'string' },
              param: { type: 'string' },
              reserved: { type: 'array', items: { type: 'string' } },
              stripOptional2LetterRegion: { type: 'boolean' },
            }),
          },
          hostMap: {
            type: 'object',
            additionalProperties: false,
            required: ['param'],
            properties: propsFromSet(schemaKeys.hostMap, {
              param: { type: 'string' },
              exact: { type: 'object', additionalProperties: { type: 'string' } },
              stripWww: { type: 'boolean' },
              suffixSubdomain: { type: 'string' },
            }),
          },
          optionalLeadingLocale: { type: 'boolean' },
          exactSegments: { oneOf: [{ type: 'boolean' }, { type: 'integer', minimum: 0 }] },
          minSegments: { type: 'integer', minimum: 0 },
          maxSegments: { type: 'integer', minimum: 0 },
          pathPrefix: { type: 'string' },
          pathSuffix: { type: 'string' },
          pathEquals: { type: 'array', items: { type: 'string' } },
          pathContainsSegment: { type: 'string' },
          excludeSegmentSuffixes: { type: 'array', items: { type: 'string' } },
          allSegmentsCharset: { $ref: '#/$defs/Charset' },
          reservedFirstSegment: { type: 'array', items: { type: 'string' } },
          scanSegment: {
            type: 'object',
            additionalProperties: false,
            required: ['param'],
            properties: propsFromSet(schemaKeys.scanSegment, {
              afterLiteral: { type: 'string' },
              lastOrBeforeLiteral: { type: 'string' },
              scanLast: { type: 'boolean' },
              param: { type: 'string' },
              charset: { $ref: '#/$defs/Charset' },
              stripPrefix: { type: 'string' },
              requirePrefix: { type: 'boolean' },
              stripSuffix: { type: 'string' },
              minLen: { type: 'integer', minimum: 0 },
              maxLen: { type: 'integer', minimum: 1 },
              transform: { $ref: '#/$defs/ParamTransform' },
            }),
          },
          splitOnSegment: {
            type: 'object',
            additionalProperties: false,
            required: ['delimiter', 'leftParam'],
            properties: propsFromSet(schemaKeys.splitOnSegment, {
              delimiter: { type: 'string' },
              leftParam: { type: 'string' },
              leftMinSegs: { type: 'integer', minimum: 0 },
              afterLiteral: { type: 'string' },
              rightParam: { type: 'string' },
              tailParam: { type: 'string' },
            }),
          },
          arcgisRestLayer: { type: 'boolean' },
          pathSegments: {
            type: 'array',
            items: {
              oneOf: [
                { type: 'string' },
                {
                  type: 'object',
                  additionalProperties: false,
                  required: ['param'],
                  properties: propsFromSet(schemaKeys.paramSegment, {
                    param: { type: 'string' },
                    charset: { $ref: '#/$defs/Charset' },
                    allowValues: { type: 'array', items: { type: 'string' } },
                    reserved: { type: 'array', items: { type: 'string' } },
                    stripPrefix: { type: 'string' },
                    stripSuffix: { type: 'string' },
                    minLen: { type: 'integer', minimum: 0 },
                    maxLen: { type: 'integer', minimum: 1 },
                    greedy: { type: 'boolean' },
                    optional: { type: 'boolean' },
                    transform: { $ref: '#/$defs/ParamTransform' },
                  }),
                },
              ],
            },
          },
          queryParams: {
            type: 'array',
            items: {
              type: 'object',
              additionalProperties: false,
              required: ['param'],
              properties: propsFromSet(schemaKeys.queryParam, {
                name: { type: 'string' },
                names: { type: 'array', items: { type: 'string' } },
                param: { type: 'string' },
                charset: { $ref: '#/$defs/Charset' },
                allowValues: { type: 'array', items: { type: 'string' } },
                minLen: { type: 'integer', minimum: 0 },
                maxLen: { type: 'integer', minimum: 1 },
                optional: { type: 'boolean' },
                default: { type: 'string' },
                transform: { $ref: '#/$defs/ParamTransform' },
              }),
            },
          },
          derivedParams: {
            type: 'object',
            additionalProperties: {
              type: 'object',
              additionalProperties: false,
              required: ['fromParam', 'transform'],
              properties: propsFromSet(schemaKeys.derivedParam, {
                fromParam: { type: 'string' },
                transform: { $ref: '#/$defs/ParamTransform' },
              }),
            },
          },
          defaults: { type: 'object', additionalProperties: { type: 'string' } },
        }),
      },
      TwinSpec: {
        type: 'object',
        additionalProperties: false,
        required: ['fetchUrl', 'kind', 'accept'],
        properties: propsFromSet(schemaKeys.twin, {
          id: { type: 'string', pattern: '^[a-z0-9][a-z0-9_-]{0,63}$' },
          fetchUrl: { type: 'string', minLength: 1 },
          fallbackFetchUrl: { type: 'string' },
          notFoundText: { type: 'string', minLength: 1, maxLength: 128 },
          rawPathParams: { type: 'array', items: { type: 'string' } },
          overridePathIf: {
            type: 'object',
            additionalProperties: false,
            required: ['matchPaths', 'newPath'],
            properties: propsFromSet(schemaKeys.overridePathIf, {
              matchPaths: { type: 'array', items: { type: 'string' } },
              newPath: { type: 'string' },
            }),
          },
          setQueryParams: { type: 'object', additionalProperties: { type: 'string' } },
          defaultQueryParams: { type: 'object', additionalProperties: { type: 'string' } },
          forwardQueryParams: {
            type: 'array',
            items: {
              type: 'object',
              additionalProperties: false,
              required: ['name'],
              properties: propsFromSet(schemaKeys.forwardQueryParam, {
                name: { type: 'string', pattern: '^[A-Za-z0-9_-]{1,64}$' },
                charset: { $ref: '#/$defs/Charset' },
                allowValues: { type: 'array', items: { type: 'string' } },
                minLen: { type: 'integer', minimum: 0 },
                maxLen: { type: 'integer', minimum: 1 },
                transform: { $ref: '#/$defs/ParamTransform' },
              }),
            },
          },
          kind: { type: 'string', enum: ['json', 'text'] },
          accept: { type: 'string', minLength: 1 },
          method: { type: 'string', enum: ['GET', 'POST'] },
          requestBody: { type: 'string', maxLength: 16384 },
          contentType: { type: 'string', maxLength: 128 },
          headers: { type: 'object', maxProperties: 8, additionalProperties: { type: 'string' } },
          maxBytes: { type: 'integer', minimum: 16384, maximum: 4194304 },
          companion: {
            type: 'object',
            additionalProperties: false,
            required: ['fetchUrl', 'intoField'],
            properties: {
              accept: { type: 'string' },
              fetchUrl: { type: 'string' },
              intoField: { type: 'string' },
              maxBytes: { type: 'integer', minimum: 4096, maximum: 1048576 },
            },
          },
          requires_page_key_opt_in: { type: 'boolean' },
          auth_mode: { type: 'string', enum: [...validAuthModes].sort((a, b) => a.localeCompare(b)) },
        }),
      },
      RouteSpec: {
        type: 'object',
        additionalProperties: false,
        required: ['match', 'twin'],
        // The fourth branch (no extract / dslV2 / uses) inherits the manifest's shared dslV2 (P35).
        oneOf: [...twinImplExactlyOneOf, routeWithoutImpl],
        allOf: [nonLegacyUsesIfThen],
        properties: propsFromSet(schemaKeys.route, {
          match: { $ref: '#/$defs/MatchSpec' },
          twin: { $ref: '#/$defs/TwinSpec' },
          extract: { $ref: '#/$defs/ExtractSpecV1' },
          dslV2: { $ref: '#/$defs/DslV2Spec' },
          uses: { $ref: '#/$defs/TwinRouteUsesRef' },
          params: { $ref: '#/$defs/RouteUsesParams' },
          justification: { type: 'string', minLength: 1, maxLength: 512, pattern: '^[ -~]*[!-~][ -~]*$' },
        }),
      },
      ExtractSpecV1: {
        type: 'object',
        additionalProperties: false,
        properties: propsFromSet(schemaKeys.extract, {
          commerceMode: { type: 'string', enum: [...VALID_COMMERCE_MODES].sort((a, b) => a.localeCompare(b)) },
          jsonMode: { type: 'string', enum: [...VALID_JSON_MODES].sort((a, b) => a.localeCompare(b)) },
          textMode: { type: 'string', enum: [...VALID_TEXT_MODES].sort((a, b) => a.localeCompare(b)) },
          icimsPortal: { type: 'boolean' },
          fallbackExtract: { $ref: '#/$defs/ExtractSpecV1' },
          vars: { type: 'object', additionalProperties: { $ref: '#/$defs/VarSpecV1' } },
          bullets: { type: 'array', items: { $ref: '#/$defs/BulletSpec' } },
          metaLine: { type: 'array', items: { $ref: '#/$defs/BulletSpec' } },
          sections: {
            type: 'array',
            items: {
              type: 'object',
              additionalProperties: false,
              properties: propsFromSet(schemaKeys.section, {
                columns: {
                  type: 'array',
                  items: {
                    type: 'object',
                    additionalProperties: false,
                    properties: propsFromSet(schemaKeys.column),
                  },
                },
                itemVars: { type: 'object', additionalProperties: { $ref: '#/$defs/VarSpecV1' } },
              }),
            },
          },
          xml: {
            type: 'object',
            additionalProperties: false,
            properties: propsFromSet(schemaKeys.xml, {
              itemVars: {
                type: 'object',
                additionalProperties: {
                  type: 'object',
                  additionalProperties: false,
                  properties: propsFromSet(schemaKeys.xmlItemVar),
                },
              },
            }),
          },
        }),
      },
      VarSpecV1: {
        type: 'object',
        additionalProperties: false,
        properties: propsFromSet(schemaKeys.varSpec, {
          format: { type: 'string', enum: [...VALID_V1_FORMATS].sort((a, b) => a.localeCompare(b)) },
        }),
      },
      BulletSpec: {
        type: 'object',
        additionalProperties: false,
        required: ['template'],
        properties: propsFromSet(schemaKeys.bullet, {
          label: { type: 'string' },
          template: { type: 'string' },
          whenVar: { type: 'string' },
          unlessVar: { type: 'string' },
        }),
      },
      HtmlRouteSpec: {
        type: 'object',
        additionalProperties: false,
        oneOf: [
          { required: ['mode'], not: { required: ['uses'] } },
          { required: ['uses'], not: { anyOf: [{ required: ['mode'] }, { required: ['dslV2'] }] } },
        ],
        allOf: [
          nonLegacyUsesIfThen,
          {
            if: { required: ['mode'] },
            then: {
              required: ['match'],
              if: { properties: { mode: { not: { const: 'dsl_v2' } } } },
              then: { not: { required: ['dslV2'] } },
            },
          },
        ],
        properties: propsFromSet(schemaKeys.htmlRoute, {
          id: { type: 'string', pattern: '^[a-z0-9][a-z0-9_-]{0,63}$' },
          match: { $ref: '#/$defs/MatchSpec' },
          mode: {
            type: 'string',
            enum: [...validHtmlModes].sort((a, b) => a.localeCompare(b)),
          },
          uses: { $ref: '#/$defs/HtmlRouteUsesRef' },
          params: { $ref: '#/$defs/RouteUsesParams' },
          justification: { type: 'string', minLength: 1, maxLength: 512, pattern: '^[ -~]*[!-~][ -~]*$' },
          dslV2: { $ref: '#/$defs/DslV2Spec' },
          vars: {
            type: 'object',
            additionalProperties: {
              type: 'object',
              additionalProperties: false,
              properties: propsFromSet(schemaKeys.htmlVar),
            },
          },
          bullets: { type: 'array', items: { $ref: '#/$defs/BulletSpec' } },
          extract: { $ref: '#/$defs/ExtractSpecV1' },
        }),
      },
      DslV2Spec: {
        type: 'object',
        additionalProperties: false,
        properties: propsFromSet(DSL_V2_SCHEMA_KEYS.spec, {
          dsl: { type: 'integer', const: 2 },
          defaults: {
            description:
              'PRIMITIVES-RFC P10: shared definitions merged into every branch (variants[].extract, fallback, own body). ' +
              'Branch keys win; collections/vars/recordFields/recordTypes/itemVars merge by entry; lists are replaced.',
            type: 'object',
            additionalProperties: false,
            properties: propsFromSet(DSL_V2_SCHEMA_KEYS.defaults, {
              guard: { $ref: '#/$defs/DslV2Spec/properties/guard' },
              source: { $ref: '#/$defs/DslV2Spec/properties/source' },
              collections: { $ref: '#/$defs/DslV2Spec/properties/collections' },
              vars: { $ref: '#/$defs/DslV2Spec/properties/vars' },
              emit: { $ref: '#/$defs/DslV2Spec/properties/emit' },
              section: { $ref: '#/$defs/DslV2Spec/properties/emit/properties/sections/items' },
            }),
          },
          guard: {
            type: 'object',
            additionalProperties: false,
            properties: propsFromSet(DSL_V2_SCHEMA_KEYS.guard, {
              never: { type: 'boolean' },
              rejectJsonError: { type: 'boolean' },
              rejectStrictJsonError: { type: 'boolean' },
              rejectWafProbe: { type: 'boolean' },
              gateChallengePlatform: { type: 'boolean' },
              rejectNegativeShell: { type: 'boolean' },
              allowMountShell: { type: 'boolean' },
              rejectWhen: { type: 'array', items: { $ref: '#/$defs/DslV2Condition' } },
              requireWhen: { type: 'array', items: { $ref: '#/$defs/DslV2Condition' } },
            }),
          },
          variants: {
            type: 'array',
            maxItems: 8,
            items: {
              type: 'object',
              additionalProperties: false,
              required: ['when', 'extract'],
              properties: {
                extract: { $ref: '#/$defs/DslV2Spec' },
                when: {
                  type: 'object',
                  additionalProperties: false,
                  properties: propsFromSet(DSL_V2_SCHEMA_KEYS.shapePredicate, {
                    condition: { $ref: '#/$defs/DslV2Condition' },
                  }),
                },
              },
            },
          },
          source: {
            // `kind` may be inherited from `defaults.source`; the compilers require it on every merged branch.
            type: 'object',
            additionalProperties: false,
            properties: propsFromSet(DSL_V2_SCHEMA_KEYS.source, {
              kind: { type: 'string', enum: [...DSL_V2_SOURCE_KINDS].sort((a, b) => a.localeCompare(b)) },
              json: {
                type: 'object',
                additionalProperties: false,
                properties: propsFromSet(DSL_V2_SCHEMA_KEYS.jsonSource, {
                  htmlFragments: {
                    type: 'array',
                    maxItems: DSL_V2_HTML_FRAGMENT_LIMITS.maxFragments,
                    items: {
                      type: 'object',
                      additionalProperties: false,
                      required: ['path'],
                      properties: propsFromSet(DSL_V2_SCHEMA_KEYS.htmlFragment, {
                        path: { type: 'string', minLength: 1, maxLength: DSL_V2_HTML_FRAGMENT_LIMITS.maxPathLen },
                        maxBytes: { type: 'integer', minimum: 0, maximum: DSL_V2_HTML_FRAGMENT_LIMITS.maxBytes },
                        selectAll: { type: 'object' },
                        tables: { type: 'object' },
                        dlKv: { type: 'object' },
                      }),
                    },
                  },
                  parseJsonFields: {
                    type: 'array',
                    maxItems: DSL_V2_PARSE_JSON_FIELDS_LIMITS.maxFields,
                    items: {
                      type: 'object',
                      additionalProperties: false,
                      required: ['path', 'intoField'],
                      properties: propsFromSet(DSL_V2_SCHEMA_KEYS.parseJsonField, {
                        path: { type: 'string', minLength: 1, maxLength: DSL_V2_PARSE_JSON_FIELDS_LIMITS.maxPathLen },
                        intoField: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                      }),
                    },
                  },
                  resolveRefs: {
                    type: 'array',
                    maxItems: DSL_V2_RESOLVE_REFS_LIMITS.maxRefs,
                    items: {
                      type: 'object',
                      additionalProperties: false,
                      required: ['targetFields', 'refKeyFields'],
                      properties: propsFromSet(DSL_V2_SCHEMA_KEYS.resolveRef, {
                        scopePaths: { type: 'array', maxItems: DSL_V2_RESOLVE_REFS_LIMITS.maxPaths, items: { type: 'string', minLength: 1, maxLength: 256 } },
                        poolPath: { type: 'string', minLength: 1, maxLength: 256 },
                        poolField: { type: 'string', minLength: 1, maxLength: 256 },
                        poolWhere: { $ref: '#/$defs/DslV2Condition' },
                        poolKeyFields: { type: 'array', minItems: 1, maxItems: DSL_V2_RESOLVE_REFS_LIMITS.maxKeys, items: { type: 'string', minLength: 1, maxLength: 128 } },
                        poolArrayKeyField: { type: 'string', minLength: 1, maxLength: 128 },
                        targetFields: { type: 'array', minItems: 1, maxItems: DSL_V2_RESOLVE_REFS_LIMITS.maxPaths, items: { type: 'string', minLength: 1, maxLength: 256 } },
                        refKeyFields: { type: 'array', minItems: 1, maxItems: DSL_V2_RESOLVE_REFS_LIMITS.maxKeys, items: { type: 'string', minLength: 1, maxLength: 128 } },
                        intoField: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                        targetIntoField: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                        ignoreCase: { type: 'boolean' },
                      }),
                    },
                  },
                }),
              },
              html: {
                type: 'object',
                additionalProperties: false,
                properties: propsFromSet(DSL_V2_SCHEMA_KEYS.htmlSource),
              },
              hydration: {
                type: 'object',
                additionalProperties: false,
                properties: propsFromSet(DSL_V2_SCHEMA_KEYS.hydrationSource, {
                  maxBytes: { type: 'integer', minimum: 0, maximum: 524288 },
                  maxDepth: { type: 'integer', minimum: 0, maximum: 24 },
                }),
              },
              xml: {
                type: 'object',
                additionalProperties: false,
                properties: propsFromSet(DSL_V2_SCHEMA_KEYS.xmlSource, {
                  maxItems: { type: 'integer', minimum: 0, maximum: 1000 },
                  tree: {
                    type: 'object',
                    additionalProperties: false,
                    properties: propsFromSet(DSL_V2_SCHEMA_KEYS.xmlTree, {
                      maxBytes: { type: 'integer', minimum: 0, maximum: DSL_V2_XML_TREE_LIMITS.maxBytes },
                      maxDepth: { type: 'integer', minimum: 0, maximum: DSL_V2_XML_TREE_LIMITS.maxDepth },
                      maxNodes: { type: 'integer', minimum: 0, maximum: DSL_V2_XML_TREE_LIMITS.maxNodes },
                      maxAttrs: { type: 'integer', minimum: 0, maximum: DSL_V2_XML_TREE_LIMITS.maxAttrs },
                      foldCase: { type: 'boolean' },
                      namespaces: { type: 'object', additionalProperties: { type: 'string' } },
                      alwaysArray: { type: 'array', maxItems: DSL_V2_XML_TREE_LIMITS.maxNames, items: { type: 'string' } },
                      mixedText: { type: 'object', additionalProperties: { type: 'string', maxLength: DSL_V2_XML_TREE_LIMITS.maxSepLen } },
                      keyAttr: { type: 'object', additionalProperties: { type: 'string' } },
                      select: {
                        type: 'object',
                        additionalProperties: {
                          type: 'object',
                          additionalProperties: false,
                          required: ['tags'],
                          properties: propsFromSet(DSL_V2_SCHEMA_KEYS.xmlTreeSelect, {
                            tags: { type: 'array', minItems: 1, maxItems: DSL_V2_XML_TREE_LIMITS.maxNames, items: { type: 'string' } },
                            maxItems: { type: 'integer', minimum: 0, maximum: DSL_V2_XML_TREE_LIMITS.maxSelectItems },
                            ancestorFields: {
                              type: 'object',
                              maxProperties: 4,
                              additionalProperties: {
                                type: 'object',
                                additionalProperties: false,
                                required: ['tag', 'field'],
                                properties: propsFromSet(DSL_V2_SCHEMA_KEYS.xmlTreeAncestorField, {
                                  tag: { type: 'string', minLength: 1 },
                                  field: { type: 'string', minLength: 1 },
                                }),
                              },
                            },
                          }),
                        },
                      },
                    }),
                  },
                }),
              },
              delimited: {
                type: 'object',
                additionalProperties: false,
                properties: propsFromSet(DSL_V2_SCHEMA_KEYS.delimitedSource, {
                  maxRows: { type: 'integer', minimum: 0, maximum: DSL_V2_LINE_READER_LIMITS.maxDelimitedRows },
                  maxBytes: { type: 'integer', minimum: 0, maximum: DSL_V2_LINE_READER_LIMITS.maxDelimitedBytes },
                  headerCase: { type: 'string', enum: ['', 'lower'] },
                  requireHeaders: { type: 'array', maxItems: DSL_V2_LINE_READER_LIMITS.maxListEntries, items: { type: 'string', minLength: 1 } },
                  requireAnyHeaders: { type: 'array', maxItems: DSL_V2_LINE_READER_LIMITS.maxListEntries, items: { type: 'string', minLength: 1 } },
                  minColumns: { type: 'integer', minimum: 0, maximum: DSL_V2_LINE_READER_LIMITS.maxDelimitedCols },
                  minNonEmptyCells: { type: 'integer', minimum: 0, maximum: DSL_V2_LINE_READER_LIMITS.maxDelimitedCols },
                  comment: { type: 'string', maxLength: 1 },
                  skipRows: { type: 'integer', minimum: 0, maximum: DSL_V2_LINE_READER_LIMITS.maxDelimitedSkipRows },
                  strictQuotes: { type: 'boolean' },
                  disableQuotes: { type: 'boolean' },
                  fixedFields: { type: 'boolean' },
                  skipShortRows: { type: 'boolean' },
                  nullValues: {
                    type: 'array',
                    maxItems: DSL_V2_LINE_READER_LIMITS.maxDelimitedNullValues,
                    items: { type: 'string', minLength: 1, maxLength: DSL_V2_LINE_READER_LIMITS.maxDelimitedNullValueBytes },
                  },
                  where: { type: 'object' },
                  dropPartialLastLine: { type: 'boolean' },
                }),
              },
              text: {
                type: 'object',
                additionalProperties: false,
                properties: propsFromSet(DSL_V2_SCHEMA_KEYS.textSource, {
                  mode: { type: 'string', enum: [...DSL_V2_TEXT_MODES] },
                  lines: {
                    type: 'object',
                    additionalProperties: false,
                    properties: propsFromSet(DSL_V2_SCHEMA_KEYS.lineReader, {
                      maxLines: { type: 'integer', minimum: 0, maximum: DSL_V2_LINE_READER_LIMITS.maxTextLines },
                      commentPrefixes: { type: 'array', maxItems: DSL_V2_LINE_READER_LIMITS.maxListEntries, items: { type: 'string', minLength: 1 } },
                      stripPrefixes: { type: 'array', maxItems: DSL_V2_LINE_READER_LIMITS.maxListEntries, items: { type: 'string', minLength: 1 } },
                      skipBlocks: {
                        type: 'array',
                        maxItems: DSL_V2_LINE_READER_LIMITS.maxSkipBlocks,
                        items: {
                          type: 'object',
                          additionalProperties: false,
                          required: ['start'],
                          properties: propsFromSet(DSL_V2_SCHEMA_KEYS.lineBlock, { start: { type: 'string', minLength: 1 } }),
                        },
                      },
                      maxLineBytes: { type: 'integer', minimum: 0, maximum: DSL_V2_LINE_READER_LIMITS.maxLineBytes },
                      set: {
                        type: 'array',
                        maxItems: DSL_V2_LINE_READER_LIMITS.maxFields,
                        items: { type: 'object', additionalProperties: false, required: ['prefix', 'field'], properties: propsFromSet(DSL_V2_SCHEMA_KEYS.linePrefixField) },
                      },
                      sticky: {
                        type: 'array',
                        maxItems: DSL_V2_LINE_READER_LIMITS.maxFields,
                        items: { type: 'object', additionalProperties: false, required: ['prefix', 'field'], properties: propsFromSet(DSL_V2_SCHEMA_KEYS.linePrefixField) },
                      },
                      keyCase: { type: 'string', enum: ['', 'lower'] },
                      allowKeys: { type: 'array', maxItems: DSL_V2_LINE_READER_LIMITS.maxAllowKeys, items: { type: 'string', minLength: 1 } },
                      blocks: { type: 'string', enum: ['', 'blank'] },
                      newBlockOnRepeat: { type: 'array', maxItems: DSL_V2_LINE_READER_LIMITS.maxListEntries, items: { type: 'string', minLength: 1 } },
                    }),
                  },
                }),
              },
            }),
          },
          collections: {
            type: 'object',
            additionalProperties: {
              type: 'object',
              additionalProperties: false,
              properties: propsFromSet(DSL_V2_SCHEMA_KEYS.collection, {
                arrayPaths: {
                  type: 'array',
                  maxItems: DSL_V2_COLLECTION_LIMITS.maxArrayPaths,
                  items: { type: 'string', minLength: 1 },
                },
                asArray: { type: 'boolean' },
                scalarRows: { type: 'boolean' },
                splitSep: { type: 'string', maxLength: 16 },
                tupleRows: {
                  type: 'object',
                  additionalProperties: false,
                  properties: propsFromSet(DSL_V2_SCHEMA_KEYS.tupleRows, {
                    headerFromFirstRow: { type: 'boolean' },
                    columnsPath: { type: 'string', maxLength: 256 },
                    emptyHeaderFallback: { type: 'string', maxLength: 64 },
                    defaultFirstHeader: { type: 'string', maxLength: 64 },
                    defaultHeaderFallback: { type: 'string', maxLength: 64 },
                    maxCols: { type: 'integer', minimum: 0, maximum: DSL_V2_AUTO_COLUMNS_LIMITS.maxCols },
                    headerMaxChars: { type: 'integer', minimum: 0, maximum: DSL_V2_AUTO_COLUMNS_LIMITS.maxChars },
                    tupleField: { type: 'string', maxLength: 256 },
                    intoField: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                    minLength: { type: 'integer', minimum: 0, maximum: DSL_V2_AUTO_COLUMNS_LIMITS.maxCols },
                  }),
                },
                findArray: {
                  type: 'object',
                  additionalProperties: false,
                  required: ['keys', 'itemKeys'],
                  properties: {
                    keys: { type: 'array', minItems: 1, maxItems: DSL_V2_FIND_ARRAY_LIMITS.maxKeys, items: { type: 'string', minLength: 1 } },
                    descend: { type: 'array', maxItems: DSL_V2_FIND_ARRAY_LIMITS.maxKeys, items: { type: 'string', minLength: 1 } },
                    itemKeys: { type: 'array', minItems: 1, maxItems: DSL_V2_FIND_ARRAY_LIMITS.maxKeys, items: { type: 'string', minLength: 1 } },
                    maxDepth: { type: 'integer', minimum: 0, maximum: DSL_V2_FIND_ARRAY_LIMITS.maxDepth },
                  },
                },
                treeWalk: {
                  type: 'object',
                  additionalProperties: false,
                  properties: propsFromSet(DSL_V2_SCHEMA_KEYS.treeWalk, {
                    rootPaths: { type: 'array', maxItems: DSL_V2_TREE_WALK_LIMITS.maxRootPaths, items: { type: 'string', minLength: 1, maxLength: 256 } },
                    maxDepth: { type: 'integer', minimum: 0, maximum: DSL_V2_TREE_WALK_LIMITS.maxDepth },
                    maxNodes: { type: 'integer', minimum: 0, maximum: DSL_V2_TREE_WALK_LIMITS.maxNodes },
                    includeRoot: { type: 'boolean' },
                    childrenKey: { type: 'string', maxLength: 64 },
                    orderKey: { type: 'string', maxLength: 64 },
                    walkObjectFields: { type: 'boolean' },
                    walkArrays: { type: 'boolean' },
                    skipKeys: { type: 'array', maxItems: DSL_V2_TREE_WALK_LIMITS.maxSkipKeys, items: { type: 'string', minLength: 1, maxLength: 64 } },
                    skipKeyPrefixes: { type: 'array', maxItems: DSL_V2_TREE_WALK_LIMITS.maxSkipPrefixes, items: { type: 'string', minLength: 1, maxLength: 32 } },
                    requireKey: { type: 'string', maxLength: 64 },
                  }),
                },
                join: {
                  type: 'object',
                  additionalProperties: false,
                  required: ['fromCollection', 'keyField', 'foreignField', 'intoField'],
                  properties: propsFromSet(DSL_V2_SCHEMA_KEYS.collectionJoin, {
                    fromCollection: { type: 'string', minLength: 1 },
                    keyField: { type: 'string', minLength: 1, maxLength: 256 },
                    foreignField: { type: 'string', minLength: 1, maxLength: 256 },
                    keyPattern: { type: 'string', maxLength: 512 },
                    ignoreCase: { type: 'boolean' },
                    intoField: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                  }),
                },
                sort: { $ref: '#/$defs/DslV2Sort' },
                reverse: { type: 'boolean' },
                pinFirst: {
                  type: 'object',
                  additionalProperties: false,
                  properties: propsFromSet(DSL_V2_SCHEMA_KEYS.pinFirst, {
                    when: { $ref: '#/$defs/DslV2Condition' },
                    fromCollection: { type: 'string', minLength: 1 },
                    keyField: { type: 'string', minLength: 1 },
                  }),
                },
                unnest: {
                  type: 'array',
                  maxItems: DSL_V2_COLLECTION_LIMITS.maxUnnestStages,
                  items: {
                    type: 'object',
                    additionalProperties: false,
                    required: ['childPath'],
                    properties: propsFromSet(DSL_V2_SCHEMA_KEYS.unnest, {
                      childPath: { type: 'string', minLength: 1 },
                      parentFields: {
                        type: 'object',
                        maxProperties: DSL_V2_COLLECTION_LIMITS.maxUnnestParentFields,
                        additionalProperties: { type: 'string', minLength: 1 },
                      },
                      keyField: { type: 'string' },
                      keepParent: { type: 'boolean' },
                      includeParent: { type: 'boolean' },
                      scalarRows: { type: 'boolean' },
                    }),
                  },
                },
                concat: {
                  type: 'array',
                  maxItems: DSL_V2_COLLECTION_LIMITS.maxConcatSources,
                  items: { type: 'string', minLength: 1 },
                },
                stopWhere: { $ref: '#/$defs/DslV2Condition' },
                filter: { $ref: '#/$defs/DslV2Filter' },
                limit: { type: 'integer', minimum: 0, maximum: 2000 },
                keepLast: { type: 'boolean' },
              }),
            },
          },
          vars: {
            type: 'object',
            additionalProperties: { $ref: '#/$defs/DslV2Var' },
          },
          emit: {
            type: 'object',
            additionalProperties: false,
            properties: propsFromSet(DSL_V2_SCHEMA_KEYS.emit, {
              recordTypes: { type: 'object', maxProperties: 64, additionalProperties: { $ref: '#/$defs/DslV2RecordType' } },
              bullets: { type: 'array', items: { $ref: '#/$defs/DslV2BulletSpec' } },
              metaLine: { type: 'array', items: { $ref: '#/$defs/DslV2BulletSpec' } },
              kvTables: {
                type: 'array',
                items: {
                  type: 'object',
                  additionalProperties: false,
                  properties: propsFromSet(DSL_V2_SCHEMA_KEYS.kvTable),
                },
              },
              sections: {
                type: 'array',
                items: {
                  type: 'object',
                  additionalProperties: false,
                  properties: propsFromSet(DSL_V2_SCHEMA_KEYS.section, {
                    emptyRecordFields: {
                      type: 'object',
                      maxProperties: DSL_V2_COLLECTION_LIMITS.maxEmptyRecordFields,
                      additionalProperties: { type: 'string' },
                    },
                    recordTypes: { type: 'object', maxProperties: 64, additionalProperties: { $ref: '#/$defs/DslV2RecordType' } },
                    stopWhere: { $ref: '#/$defs/DslV2Condition' },
                filter: { $ref: '#/$defs/DslV2Filter' },
                    itemVars: { type: 'object', additionalProperties: { $ref: '#/$defs/DslV2Var' } },
                    limit: { type: 'integer', minimum: 0, maximum: 2000 },
                    limitVar: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                    limitAfterRequire: { type: 'boolean' },
                    rowNumberVar: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                    tableSeparator: { type: 'string', enum: ['compact', 'compactTrailingSpace'] },
                    listStyle: { type: 'string', enum: ['bullet', 'ordered', 'none'] },
                    autoColumns: { $ref: '#/$defs/DslV2AutoColumns' },
                    sort: { $ref: '#/$defs/DslV2Sort' },
                    reverse: { type: 'boolean' },
                  }),
                },
              },
              pagination: {
                type: 'object',
                additionalProperties: false,
                properties: propsFromSet(DSL_V2_SCHEMA_KEYS.pagination, {
                  totalOnly: { type: 'boolean' },
                  onlyWhenTruncated: { type: 'boolean' },
                  pageSize: { type: 'integer', minimum: 1, maximum: 2000 },
                  nextCursorVar: { type: 'string', minLength: 1, maxLength: 64 },
                  pageInfo: {
                    type: 'object',
                    additionalProperties: false,
                    properties: propsFromSet(DSL_V2_SCHEMA_KEYS.pagePagination, {
                      pageVar: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                      limit: { type: 'integer', minimum: 0, maximum: 2000 },
                      limitVar: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                      nextUrlVar: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                      onlyWhenTruncated: { type: 'boolean' },
                    }),
                  },
                }),
              },
            }),
          },
          fallback: { $ref: '#/$defs/DslV2Spec' },
        }),
      },
      DslV2Sort: {
        type: 'array',
        maxItems: DSL_V2_VERSION_LIMITS.maxSortKeys,
        items: {
          type: 'object',
          additionalProperties: false,
          properties: propsFromSet(DSL_V2_SCHEMA_KEYS.sortKey, {
            field: { type: 'string', minLength: 1 },
            paths: {
              type: 'array',
              minItems: 1,
              maxItems: DSL_V2_SORT_LIMITS.maxPaths,
              items: { type: 'string', minLength: 1 },
            },
            when: { $ref: '#/$defs/DslV2Condition' },
            dir: { type: 'string', enum: ['asc', 'desc'] },
            type: { type: 'string', enum: [...DSL_V2_SORT_TYPES] },
            order: {
              type: 'array',
              minItems: 1,
              maxItems: DSL_V2_SORT_LIMITS.maxOrderValues,
              items: { type: 'string', minLength: 1, maxLength: DSL_V2_SORT_LIMITS.maxOrderValueLen },
            },
            pattern: { type: 'string', minLength: 1, maxLength: DSL_V2_CONDITION_MAX_REGEX_BYTES },
            plainMaxChars: { type: 'integer', minimum: 1, maximum: DSL_V2_SORT_LIMITS.maxPlainChars },
          }),
        },
      },
      DslV2AutoColumns: (() => {
        const L = DSL_V2_AUTO_COLUMNS_LIMITS;
        const strList = { type: 'array', maxItems: L.maxListEntries, items: { type: 'string', minLength: 1 } };
        const exclude = {
          type: 'object',
          additionalProperties: false,
          properties: propsFromSet(DSL_V2_SCHEMA_KEYS.autoColumnsExclude, { prefixes: strList, keys: strList }),
        };
        const keySource = {
          from: { type: 'string', enum: [...DSL_V2_AUTO_COLUMNS_FROM] },
          firstN: { type: 'integer', minimum: 0, maximum: L.maxFirstN },
          exclude,
          pinFirst: strList,
          order: { type: 'string', enum: ['document'] },
        };
        const chars = { type: 'integer', minimum: 0, maximum: L.maxChars };
        return {
          type: 'object',
          additionalProperties: false,
          required: ['from'],
          properties: propsFromSet(DSL_V2_SCHEMA_KEYS.autoColumns, {
            ...keySource,
            fallback: {
              type: 'object',
              additionalProperties: false,
              required: ['from'],
              properties: propsFromSet(DSL_V2_SCHEMA_KEYS.autoColumnsKeySource, keySource),
            },
            labelsPath: { type: 'string', maxLength: 256 },
            labelField: { type: 'string', maxLength: 64 },
            maxCols: { type: 'integer', minimum: 0, maximum: L.maxCols },
            headerMaxChars: chars,
            cellMaxChars: chars,
            emptyValue: { type: 'string', maxLength: 64 },
            defaultFirstHeader: { type: 'string', maxLength: DSL_V2_AUTO_COLUMNS_HEADER_FALLBACK_MAX },
            headerFallback: { type: 'string', maxLength: DSL_V2_AUTO_COLUMNS_HEADER_FALLBACK_MAX },
            skipEmptyRows: { type: 'boolean' },
            records: {
              type: 'object',
              additionalProperties: false,
              properties: propsFromSet(DSL_V2_SCHEMA_KEYS.autoColumnsRecords, {
                keys: { type: 'string', enum: ['columns', 'row', 'headers', 'headersSnake'] },
                col0Key: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                maxFields: { type: 'integer', minimum: 0, maximum: L.maxRecordFields },
                maxChars: chars,
                keepEmpty: { type: 'boolean' },
                keepEmptyValues: { type: 'boolean' },
              }),
            },
          }),
        };
      })(),
      DslV2RecordType: {
        oneOf: [
          { type: 'string', enum: [...DSL_V2_RECORD_TYPES].filter((t) => t !== 'objects' && t !== 'object' && t !== 'map') },
          {
            type: 'object',
            additionalProperties: false,
            properties: {
              type: { type: 'string', enum: [...DSL_V2_RECORD_TYPES] },
              path: { type: 'string', maxLength: 256 },
              paths: {
                type: 'array',
                minItems: 1,
                maxItems: DSL_V2_RECORD_OBJECT_LIMITS.maxPaths,
                items: { type: 'string', minLength: 1, maxLength: 256 },
              },
              template: { type: 'string', maxLength: 256 },
              steps: {
                type: 'array',
                maxItems: DSL_V2_RECORD_OBJECT_LIMITS.maxSteps,
                items: { $ref: '#/$defs/DslV2Var/properties/steps/items' },
              },
              sep: { type: 'string', maxLength: 16 },
              keepEmpty: { type: 'boolean' },
              defaultEmpty: { type: 'boolean' },
              omitEmpty: { type: 'boolean' },
              preserveNewlines: { type: 'boolean' },
              unlessField: { type: 'string', minLength: 1, maxLength: DSL_V2_RECORD_OBJECT_LIMITS.maxKeyBytes },
              firstOnly: { type: 'boolean' },
              unwrapField: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
              whenVar: { type: 'string', pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
              itemVars: {
                type: 'object',
                maxProperties: DSL_V2_EACH_MAX_VARS,
                propertyNames: { pattern: '^[A-Za-z_][A-Za-z0-9_]{0,63}$' },
                additionalProperties: { $ref: '#/$defs/DslV2Var' },
              },
              keyField: { type: 'string', minLength: 1, maxLength: 64 },
              valuePaths: {
                type: 'array',
                maxItems: DSL_V2_RECORD_OBJECT_LIMITS.maxPaths,
                items: { type: 'string', maxLength: 256 },
              },
              excludeKeys: {
                type: 'array',
                maxItems: DSL_V2_RECORD_OBJECT_LIMITS.maxMapExcludeKeys,
                items: { type: 'string', minLength: 1, maxLength: DSL_V2_RECORD_OBJECT_LIMITS.maxKeyBytes },
              },
              mergePaths: { type: 'boolean' },
              inline: { type: 'boolean' },
              fields: {
                type: 'object',
                description: 'type objects only: sub-field name -> record type, each read at its path relative to the element (PRIMITIVES-RFC P1).',
                minProperties: 1,
                maxProperties: DSL_V2_RECORD_OBJECT_LIMITS.maxFields,
                propertyNames: { minLength: 1, maxLength: DSL_V2_RECORD_OBJECT_LIMITS.maxKeyBytes },
                additionalProperties: { $ref: '#/$defs/DslV2RecordType' },
              },
              maxItems: {
                type: 'integer',
                minimum: 0,
                maximum: DSL_V2_RECORD_OBJECT_LIMITS.maxItems,
                description: 'type objects only: keep at most this many objects (0 = 256).',
              },
            },
          },
        ],
      },
      DslV2BulletSpec: {
        type: 'object',
        additionalProperties: false,
        required: ['template'],
        properties: propsFromSet(DSL_V2_SCHEMA_KEYS.bullet, {
          label: { type: 'string' },
          template: { type: 'string' },
          whenVar: { type: 'string' },
          unlessVar: { type: 'string' },
          colonInsideBold: { type: 'boolean' },
        }),
      },
      DslV2Condition: {
        type: 'object',
        additionalProperties: false,
        anyOf: [{ required: ['op'] }, { required: ['all'] }, { required: ['any'] }],
        properties: propsFromSet(DSL_V2_SCHEMA_KEYS.condition, {
          fields: { type: 'array', minItems: 1, maxItems: 16, items: { type: 'string', minLength: 1, maxLength: 256 } },
          op: { type: 'string', enum: [...DSL_V2_CONDITION_OPS].sort((a, b) => a.localeCompare(b)) },
          valueVar: { type: 'string' },
          caseInsensitive: { type: 'boolean' },
          fieldTypes: { type: 'array', maxItems: DSL_V2_PATH_TYPES.length, uniqueItems: true, items: { type: 'string', enum: [...DSL_V2_PATH_TYPES] } },
          not: { type: 'boolean' },
          all: { type: 'array', maxItems: DSL_V2_CONDITION_MAX_LEAVES, items: { $ref: '#/$defs/DslV2Condition' } },
          any: { type: 'array', maxItems: DSL_V2_CONDITION_MAX_LEAVES, items: { $ref: '#/$defs/DslV2Condition' } },
        }),
      },
      DslV2Filter: {
        type: 'object',
        additionalProperties: false,
        properties: propsFromSet(DSL_V2_SCHEMA_KEYS.filter, {
          all: { type: 'array', items: { $ref: '#/$defs/DslV2Condition' } },
          any: { type: 'array', items: { $ref: '#/$defs/DslV2Condition' } },
        }),
      },
      DslV2Var: {
        type: 'object',
        additionalProperties: false,
        properties: propsFromSet(DSL_V2_SCHEMA_KEYS.varSpec, {
          each: { $ref: '#/$defs/DslV2Var' },
          eachEntries: { type: 'boolean' },
          regexSplit: {
            type: 'object',
            additionalProperties: false,
            required: ['template', 'pattern', 'limit'],
            description: 'PRIMITIVES-RFC P33: split an expanded template on an RE2 separator into the element list of `each`.',
            properties: propsFromSet(DSL_V2_SCHEMA_KEYS.regexSplit, {
              template: { type: 'string', minLength: 1, maxLength: DSL_V2_REGEX_SPLIT_LIMITS.maxTemplateBytes },
              pattern: { type: 'string', minLength: 1, maxLength: DSL_V2_REGEX_SPLIT_LIMITS.maxPatternBytes },
              limit: { type: 'integer', minimum: 1, maximum: DSL_V2_REGEX_SPLIT_LIMITS.maxParts },
            }),
          },
          dedupe: {
            type: 'object',
            additionalProperties: false,
            properties: propsFromSet(DSL_V2_SCHEMA_KEYS.eachDedupe, { ignoreCase: { type: 'boolean' } }),
          },
          preferWhere: {
            type: 'object',
            additionalProperties: false,
            properties: propsFromSet(DSL_V2_SCHEMA_KEYS.preferWhere, {
              path: { type: 'string' },
              equals: { type: 'string' },
              when: { $ref: '#/$defs/DslV2Condition' },
              fallbackEquals: { type: 'string' },
              fallbackLast: { type: 'boolean' },
              fallbackFirst: { type: 'boolean' },
            }),
          },
          steps: {
            type: 'array',
            maxItems: 16,
            items: {
              type: 'object',
              additionalProperties: false,
              required: ['op'],
              properties: propsFromSet(DSL_V2_SCHEMA_KEYS.step, {
                op: { type: 'string', enum: [...DSL_V2_STEP_OPS].sort((a, b) => a.localeCompare(b)) },
                when: { $ref: '#/$defs/DslV2Condition' },
                pattern: { type: 'string', minLength: 1, maxLength: DSL_V2_SCALAR_LIMITS.regexPatternBytes, description: 'regex: RE2 pattern (no lookaround or backreferences).' },
                key: { type: 'string', minLength: 1, maxLength: 128 },
                ifAbsent: { type: 'boolean' },
                noImages: { type: 'boolean' },
                publicHttpsImagesOnly: { type: 'boolean' },
                mode: { type: 'string', enum: [...DSL_V2_REGEX_MODES, ...DSL_V2_URL_ESCAPE_MODES, ...DSL_V2_URL_QUERY_MODES, ...DSL_V2_TO_INT_MODES, ...DSL_V2_TREE_TEXT_MODES, ...DSL_V2_PLAIN_FIELD_MODES, ...DSL_V2_RESOLVE_URL_MODES], description: 'regex: match|capture|replace|findAll. urlEncode/urlDecode: query|path|component. urlQuery: get|set|delete. toInt: strict|truncate. treeText: editorjs. plainField: escapeMarkdown|richMarkdown. resolveUrl: encode.' },
                group: { type: 'integer', minimum: 0, maximum: 9 },
                dedupe: { type: 'boolean', description: 'regex findAll: drop repeated matches (after case).' },
                maxMatches: { type: 'integer', minimum: 0, maximum: DSL_V2_REGEX_FIND_ALL_MAX, description: 'regex findAll: raw matches scanned (default 4096).' },
                type: { type: 'string', enum: [...DSL_V2_AGGREGATE_TYPES], description: 'max/min: element order (str|num|date|version|semverCore; default str).' },
                fn: { type: 'string', enum: [...DSL_V2_MATH_FNS] },
                args: { type: 'array', maxItems: DSL_V2_SCALAR_LIMITS.mathArgs, items: { type: 'string', maxLength: DSL_V2_SCALAR_LIMITS.argBytes } },
                decimals: { type: 'integer', minimum: 0, maximum: DSL_V2_SCALAR_LIMITS.mathDecimals },
                scheme: { type: 'string', enum: [...DSL_V2_CHECK_DIGIT_SCHEMES], description: 'checkDigit: identifier checksum scheme.' },
                normalize: { type: 'string', enum: [...DSL_V2_CHECK_DIGIT_NORMALIZE], description: 'checkDigit: gtin14 left-pads a valid GTIN to 14 digits.' },
                date: {
                  type: 'object',
                  additionalProperties: false,
                  properties: propsFromSet(DSL_V2_SCHEMA_KEYS.dateFormat, {
                    layouts: {
                      type: 'array',
                      maxItems: DSL_V2_MAX_DATE_LAYOUTS,
                      uniqueItems: true,
                      items: { type: 'string', enum: [...DSL_V2_DATE_LAYOUTS] },
                      description: 'formatDate: ordered layout-table names; only these are tried (excludes inputLayouts and epochUnit).',
                    },
                    min: { type: 'string', pattern: '^\\d{4}-\\d{2}-\\d{2}(T\\d{2}:\\d{2}:\\d{2}Z)?$', description: 'formatDate: inclusive UTC lower bound.' },
                    max: { type: 'string', pattern: '^\\d{4}-\\d{2}-\\d{2}(T\\d{2}:\\d{2}:\\d{2}Z)?$', description: 'formatDate: inclusive UTC upper bound.' },
                  }),
                },
              }),
            },
          },
        }),
      },
    },
  };
}

/**
 * Discovers all adapter manifest files across BOTH layouts:
 *  - `internal/extract/adapters/<category>/<id>/adapter.yaml`
 *  - `internal/extract/manifests/*.yaml`
 */
export function discoverManifestFiles(repoRoot) {
  const entries = [];
  const adaptersRoot = join(repoRoot, 'internal', 'extract', 'adapters');
  if (existsSync(adaptersRoot)) {
    const categories = readdirSync(adaptersRoot, { withFileTypes: true })
      .filter((d) => d.isDirectory() && d.name !== 'all')
      .map((d) => d.name)
      .sort((a, b) => a.localeCompare(b));
    for (const category of categories) {
      const catDir = join(adaptersRoot, category);
      const ids = readdirSync(catDir, { withFileTypes: true })
        .filter((d) => d.isDirectory())
        .map((d) => d.name)
        .sort((a, b) => a.localeCompare(b));
      for (const id of ids) {
        const yamlPath = join(catDir, id, 'adapter.yaml');
        if (existsSync(yamlPath)) {
          entries.push({
            fullPath: yamlPath,
            label: `adapters/${category}/${id}/adapter.yaml`,
            layout: 'new',
            expectedCategory: category,
            expectedId: id,
            readmePath: join(catDir, id, 'README.md'),
          });
        }
      }
    }
  }

  const manifestsDir = join(repoRoot, 'internal', 'extract', 'manifests');
  if (existsSync(manifestsDir)) {
    const yamlFiles = readdirSync(manifestsDir)
      .filter((f) => f.endsWith('.yaml') || f.endsWith('.yml'))
      .sort((a, b) => a.localeCompare(b));
    for (const file of yamlFiles) {
      entries.push({
        fullPath: join(manifestsDir, file),
        label: file,
        layout: 'legacy',
        expectedCategory: null,
        expectedId: null,
        readmePath: null,
      });
    }
  }
  return entries;
}
