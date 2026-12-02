/**
 * Declarative YAML v2 Site Adapter Bridge (`hub/src/extractors/declarative.ts`).
 *
 * Delegates all YAML/JSON manifest parsing, M2/H7 host-claim & twin validation, URL route matching,
 * pre-fetch twin resolution/formatting, and all 10 post-fetch HTML DOM/XML/hydration modes directly to the
 * single Go implementation (`internal/extract/declarative.go` + `internal/extract/declarative_html.go`)
 * compiled into `edgefetch-core.wasm` — zero `yaml` or `htmlparser2` runtime dependencies.
 */

import compiledBundleJson from '../generated/compiled.json';
import { callCoreWasm, callCoreWasmRaw, callCoreWasmRawMetaPair } from '../wasm-bridge';
import {
  buildDeclarativeCatalogSpec,
  enrichShopifyProductFromJson,
  formatBigCommerceXmlSitemap,
  formatMagento2RenderInfoJson,
  formatSfccProductVariationJson,
  formatShopifyProductsFeedTwin,
  formatSquarespaceCommerceJson,
  formatWave2aCommerceMode,
  formatWcStoreApiListTwin,
  formatWcStoreApiProductTwin,
  VALID_CATALOG_PLATFORMS,
  type DeclarativeCatalogConfig,
} from './commerce-engine';
import type {
  AdapterAuthMode,
  AdapterCategory,
  DeclarativeDetectOnlySpec,
  HtmlExtractContext,
  HtmlFragmentConverter,
  PostFetchSiteResult,
  SiteAdapter,
  SiteExtractorTwin,
  TwinCompanion,
  TwinFormattedDoc,
  TwinMatchContext,
} from './types';

export type { DeclarativeDetectOnlySpec };

export type DeclarativeCharset =
  | 'alnum'
  | 'alnum_dash'
  | 'slug'
  | 'pkg'
  | 'model_slug'
  | 'doi_rest'
  | 'safe_subpath'
  | 'digits'
  | 'socrata_4x4'
  | 'cve_id'
  | 'openalex_work'
  | 'pmc_id'
  | 'nct_id'
  | 'npm_scope'
  | 'npm_pkg'
  | 'at_handle'
  | 'url_seg'
  | 'arxiv_id'
  | 'leading_digits_slug'
  | 'brew_id'
  | 'cpsc_recall_num'
  | 'hex'
  | 'cpsc_query_term';

export type DeclarativeParamTransform =
  | 'lower'
  | 'upper'
  | 'pad10_zero'
  | 'strip_leading_zeros'
  | 'leading_digits'
  | 'strip_dashes';

export interface DeclarativeParamSegment {
  param: string;
  charset?: DeclarativeCharset;
  allowValues?: string[];
  reserved?: string[];
  stripPrefix?: string;
  stripSuffix?: string;
  minLen?: number;
  maxLen?: number;
  greedy?: boolean;
  optional?: boolean;
  transform?: DeclarativeParamTransform;
}

export type DeclarativeSegmentSpec = string | DeclarativeParamSegment;

export interface DeclarativeQueryParamSpec {
  name?: string;
  names?: string[];
  param: string;
  charset?: DeclarativeCharset;
  allowValues?: string[];
  minLen?: number;
  maxLen?: number;
  optional?: boolean;
  default?: string;
  transform?: DeclarativeParamTransform;
}

export interface DeclarativeHostSubdomainSpec {
  suffix: string;
  param: string;
  reserved?: string[];
  stripOptional2LetterRegion?: boolean;
}

export interface DeclarativeHostMapSpec {
  param: string;
  exact?: Record<string, string>;
  stripWww?: boolean;
  suffixSubdomain?: string;
}

export interface DeclarativeScanSegmentSpec {
  afterLiteral?: string;
  lastOrBeforeLiteral?: string;
  scanLast?: boolean;
  param: string;
  charset?: DeclarativeCharset;
  stripPrefix?: string;
  stripSuffix?: string;
  minLen?: number;
  maxLen?: number;
  transform?: DeclarativeParamTransform;
}

export interface DeclarativeSplitSegmentSpec {
  delimiter: string;
  leftParam: string;
  leftMinSegs?: number;
  afterLiteral?: string;
  rightParam?: string;
  tailParam?: string;
}

export interface DeclarativeDerivedParamSpec {
  fromParam: string;
  transform: DeclarativeParamTransform;
}

export interface DeclarativeMatchSpec {
  anyOf?: DeclarativeMatchSpec[];
  hosts?: string[];
  excludeHosts?: string[];
  socrataHost?: boolean;
  hostSubdomain?: DeclarativeHostSubdomainSpec;
  hostMap?: DeclarativeHostMapSpec;
  optionalLeadingLocale?: boolean;
  exactSegments?: boolean | number;
  minSegments?: number;
  maxSegments?: number;
  pathPrefix?: string;
  pathSuffix?: string;
  pathEquals?: string[];
  pathContainsSegment?: string;
  excludeSegmentSuffixes?: string[];
  allSegmentsCharset?: DeclarativeCharset;
  reservedFirstSegment?: string[];
  scanSegment?: DeclarativeScanSegmentSpec;
  splitOnSegment?: DeclarativeSplitSegmentSpec;
  arcgisRestLayer?: boolean;
  pathSegments?: DeclarativeSegmentSpec[];
  queryParams?: DeclarativeQueryParamSpec[];
  derivedParams?: Record<string, DeclarativeDerivedParamSpec>;
  defaults?: Record<string, string>;
}

export interface DeclarativePathOverrideSpec {
  matchPaths: string[];
  newPath: string;
}

export interface DeclarativeTwinSpec {
  id?: string;
  fetchUrl: string;
  rawPathParams?: string[];
  overridePathIf?: DeclarativePathOverrideSpec;
  setQueryParams?: Record<string, string>;
  defaultQueryParams?: Record<string, string>;
  kind: 'json' | 'text';
  accept: string;
  method?: 'GET' | 'POST';
  requestBody?: string;
  contentType?: string;
  headers?: Record<string, string>;
  maxBytes?: number;
  requires_page_key_opt_in?: boolean;
  auth_mode?: AdapterAuthMode;
}

export interface DeclarativeDynamicKeyPath {
  base: string;
  keyVar: string;
  subPath?: string;
}

export interface DeclarativeSubFieldsJoin {
  fields: string[];
  sep: string;
  fallbackField?: string;
}

export type DeclarativeVarFormat =
  | 'trim'
  | 'strip_tags'
  | 'jats_abstract'
  | 'int_comma'
  | 'usd_compact'
  | 'usd_per_million_tokens'
  | 'date_parts'
  | 'bool_map'
  | 'array_len'
  | 'array_len_comma'
  | 'object_keys'
  | 'epoch_sec_date'
  | 'epoch_ms_date'
  | 'inverted_abstract'
  | 'gitlab_blob_html'
  | 'html_to_md'
  | 'se_markdown'
  | 'strip_leading_h1'
  | 'fiscal_mmdd'
  | 'pubchem_toc'
  | 'nested_sub_values'
  | 'bytes_human';

export interface DeclarativeNestedSubValuesSpec {
  arrayPath: string;
  subArrayField: string;
  valueField: string;
  excludeValues?: string[];
  limit?: number;
  join?: string;
}

export interface DeclarativeReplaceSpec {
  from: string;
  to: string;
}

export interface DeclarativeFindInArray {
  arrayPath: string;
  langField: string;
  langValue: string;
  valueField: string;
}

export interface DeclarativePreferWhere {
  path: string;
  equals: string;
  fallbackEquals?: string;
  fallbackLast?: boolean;
}

export interface DeclarativeVarSpec {
  paths?: string[];
  dynamicKeyPath?: DeclarativeDynamicKeyPath;
  nestedSubValues?: DeclarativeNestedSubValuesSpec;
  tocHeading?: string;
  findInArrayLang?: DeclarativeFindInArray;
  preferWhere?: DeclarativePreferWhere;
  template?: string;
  whenVars?: string[];
  whenAnyVars?: string[];
  fallbackVar?: string;
  firstNonMatchingKey?: string;
  subField?: string;
  subFieldsJoin?: DeclarativeSubFieldsJoin;
  itemWrap?: string;
  join?: string;
  limit?: number;
  format?: DeclarativeVarFormat;
  trueValue?: string;
  falseValue?: string;
  stripFrontmatter?: boolean;
  stripPrefix?: string;
  stripSuffix?: string;
  replaceAll?: DeclarativeReplaceSpec;
  excludeEquals?: string;
  equalsVar?: string;
  trim?: boolean;
  upper?: boolean;
  lower?: boolean;
  requireHttps?: boolean;
  requireHttpPrefix?: boolean;
  sliceMax?: number;
  default?: string;
  fallbackTemplate?: string;
}

export interface DeclarativeBulletSpec {
  label?: string;
  template: string;
  whenVar?: string;
  unlessVar?: string;
}

export interface DeclarativeTableColumn {
  header: string;
  paths?: string[];
  template?: string;
  format?: DeclarativeVarFormat;
  trueValue?: string;
  falseValue?: string;
  subField?: string;
  join?: string;
  limit?: number;
  maxLen?: number;
  default?: string;
}

export interface DeclarativeSectionFilterSpec {
  field: string;
  equals?: string;
  notEquals?: string;
  truthy?: boolean;
}

export interface DeclarativeDedupeSpec {
  keyFields: string[];
  keepFirst?: boolean;
}

export interface DeclarativeParallelArraysSpec {
  keysPath: string;
  valuesPaths: Record<string, string>;
}

export interface DeclarativeSortSpec {
  field: string;
  order?: 'asc' | 'desc';
}

export interface DeclarativePaginationMetaSpec {
  totalPath?: string;
  nextCursorPath?: string;
  hasMorePath?: string;
}

export interface DeclarativeTreeCommentsSpec {
  childrenPath: string;
  authorField: string;
  bodyField: string;
  scoreField?: string;
  maxDepth?: number;
  maxNodes?: number;
}

export interface DeclarativeSectionSpec {
  heading?: string;
  whenVar?: string;
  unlessVar?: string;
  bodyVar?: string;
  codeVar?: string;
  codeLang?: string;
  codeLangVar?: string;
  markdownTemplate?: string;
  arrayPath?: string;
  parallelArrays?: DeclarativeParallelArraysSpec;
  filter?: DeclarativeSectionFilterSpec;
  dedupe?: DeclarativeDedupeSpec;
  sort?: DeclarativeSortSpec;
  limit?: number;
  columns?: DeclarativeTableColumn[];
  itemVars?: Record<string, DeclarativeVarSpec>;
  requireItemVar?: string;
  collectLinkVars?: string[];
  itemTemplate?: string;
  itemHeadingTemplate?: string;
  itemBodyVar?: string;
  linkTemplate?: string;
  treeComments?: DeclarativeTreeCommentsSpec;
  paginationMeta?: DeclarativePaginationMetaSpec;
  emptyText?: string;
}

export interface DeclarativeXmlItemVarSpec {
  tags?: string[];
  attr?: { tag?: string; attr: string; whenAttrEquals?: { attr: string; value: string } };
  format?: 'strip_tags' | 'html_to_md' | 'jats_abstract' | 'trim';
  sliceMax?: number;
}

export interface DeclarativeXmlSpec {
  mode?: 'feed_entries' | 'jats_article' | 'items_table';
  rootTitleTag?: string;
  rootDescriptionTag?: string;
  itemTag?: string;
  limit?: number;
  itemVars?: Record<string, DeclarativeXmlItemVarSpec>;
  columns?: DeclarativeTableColumn[];
  itemHeadingTemplate?: string;
  itemMetaTemplate?: string;
  itemBodyVar?: string;
  linkVar?: string;
}

export type DeclarativeCommerceMode =
  | 'shopify_product'
  | 'shopify_product_js'
  | 'shopify_catalog_page'
  | 'woocommerce_catalog_page'
  | 'woocommerce_product'
  | 'squarespace_json'
  | 'bigcommerce_sitemap'
  | 'sfcc_variation'
  | 'magento2_render_info'
  | 'vtex_product'
  | 'sap_occ_product'
  | 'oracle_commerce_product'
  | 'hcl_wcs_product'
  | 'lightspeed_ecom_json'
  | 'ecwid_v3_json'
  | 'big_cartel_json'
  | 'spree_solidus_json'
  | 'medusa_product'
  | 'saleor_graphql'
  | 'prestashop_quickview';

export interface DeclarativeCodeByPathSpec {
  pathParam: string;
  rawIfMarkdown?: boolean;
}

export type DeclarativeJsonMode =
  | 'nuget_registration'
  | 'paylocity_feed'
  | 'algolia_search'
  | 'searchspring_search'
  | 'bazaarvoice_reviews'
  | 'powerreviews_reviews'
  | 'yotpo_reviews'
  | 'stockist_locations'
  | 'storemapper_locations'
  | 'storerocket_locations'
  | 'yext_locator'
  | 'khoros_message'
  | 'statuspage_v2'
  | 'aem_model'
  | 'arc_xp_ans'
  | 'townnews_blox_json'
  | 'constructor_io'
  | 'bloomreach_discovery'
  | 'klevu'
  | 'coveo'
  | 'small_search'
  | 'okendo_reviews'
  | 'judgeme_reviews'
  | 'stamped_loox_junip_reviews'
  | 'dealer_locator_pack'
  | 'bike_index_json'
  | 'trailforks_api_json'
  | 'confluence_public'
  | 'notion_public_site'
  | 'vanilla_forums'
  | 'status_page_pack'
  | 'changelog_roadmap_json'
  | 'headless_cms_doc'
  | 'hubspot_hubdb_json'
  | 'congress_gov_json'
  | 'regulations_gov_json'
  | 'courtlistener_v4_json'
  | 'ecfr_api_json'
  | 'state_legislatures_json'
  | 'municode_json'
  | 'fec_json'
  | 'senate_lda_json'
  | 'sam_gov_json'
  | 'grants_gov_json'
  | 'fpds_sam_awards_json'
  | 'treasury_fiscal_json'
  | 'propublica_nonprofit_json'
  | 'irs_teos_json'
  | 'fdic_bankfind_json'
  | 'ncua_json'
  | 'cfpb_complaints_json'
  | 'opencorporates_json'
  | 'state_sos_json'
  | 'fred_json'
  | 'bls_json'
  | 'bea_json'
  | 'census_json'
  | 'eia_json'
  | 'usda_fdc_json'
  | 'usda_nass_json'
  | 'college_scorecard_json'
  | 'nces_ipeds_json'
  | 'nppes_npi_json'
  | 'cms_data_json'
  | 'dailymed_list_json'
  | 'rxnorm_json'
  | 'medlineplus_connect_json'
  | 'cdc_healthdata_json'
  | 'samhsa_locator_json'
  | 'fmcsa_safer_json'
  | 'bts_transtats_json'
  | 'transitland_json'
  | 'fueleconomy_json'
  | 'weather_gov_json'
  | 'noaa_ncei_cdo_json'
  | 'noaa_tides_json'
  | 'usgs_water_json'
  | 'usgs_earthquakes_json'
  | 'nasa_apis_json'
  | 'epa_envirofacts_json'
  | 'airnow_json'
  | 'fema_openfema_json'
  | 'nps_json'
  | 'ridb_json'
  | 'usfs_blm_trails_json'
  | 'openstreetmap_json'
  | 'uspto_patentsview_json'
  | 'uspto_tsdr_json'
  | 'copyright_office_json'
  | 'loc_gov_json'
  | 'chronicling_america_json'
  | 'national_archives_json'
  | 'dpla_json'
  | 'smithsonian_open_access_json'
  | 'hathitrust_json'
  | 'bestbuy_json'
  | 'walmart_json'
  | 'ebay_json'
  | 'etsy_json'
  | 'kroger_json'
  | 'wp_vip_posts_json'
  | 'nyt_api_json'
  | 'medium_json'
  | 'newsletter_ghost_json'
  | 'apple_podcast_lookup_json'
  | 'vimeo_oembed_json'
  | 'wistia_media_json'
  | 'brightcove_playback_json'
  | 'jwplayer_json'
  | 'twitch_kick_json'
  | 'rumble_odysee_json'
  | 'usajobs_json'
  | 'paycom_json'
  | 'adp_wfn_json'
  | 'eightfold_job_json'
  | 'eightfold_board_json'
  | 'deps_dev_json'
  | 'libraries_io_json'
  | 'pubdev_json'
  | 'anaconda_json'
  | 'flathub_json'
  | 'snapcraft_json'
  | 'aur_json'
  | 'winget_json'
  | 'repology_json'
  | 'mcp_registry_json'
  | 'smithery_registry_json'
  | 'openapi_postman_json'
  | 'kaggle_json'
  | 'yelp_fusion_json'
  | 'google_places_json'
  | 'foursquare_places_json'
  | 'eventbrite_json'
  | 'ticketmaster_json'
  | 'dkan_metastore_json'
  | 'dkan_datastore_json'
  | 'opendatasoft_dataset_json'
  | 'opendatasoft_records_json'
  | 'taleo_searchjobs_json'
  | 'shopify_storefront_graphql_json'
  | 'laserfiche_doc_json'
  | 'laserfiche_folder_json'
  | 'hud_user_json'
  | 'fhfa_hpi_json'
  | 'mlb_statsapi_json'
  | 'nhl_api_json'
  | 'strava_segments_json'
  | 'speakerdeck_oembed_json'
  | 'typeform_json'
  | 'calendly_booking_json'
  | 'bosch_ebike_error_code_json'
  | 'finra_brokercheck_json'
  | 'ncaa_espn_json'
  | 'civicclerk_json'
  | 'primegov_json'
  | 'tyler_energov_json'
  | 'opengov_json'
  | 'arcgis_hub_json'
  | 'junar_tyler_json'
  | 'coursedog_json'
  | 'canvas_course_json'
  | 'edx_course_json'
  | 'neogov_json'
  | 'bullhorn_joborder_json'
  | 'staffing_ats_json'
  | 'manatal_jobs_json'
  | 'smb_ats_json'
  | 'runsignup_json'
  | 'bikereg_json'
  | 'lemmy_json'
  | 'peertube_json'
  | 'fediverse_pack_json'
  | 'q4_ir_json'
  | 'shopify_filter_apps_json'
  | 'rebuy_searchanise_json'
  | 'usitc_hts_json'
  | 'cbp_cross_json'
  | 'trade_gov_csl_json'
  | 'dol_enforcement_json'
  | 'fcc_ecfs_json'
  | 'fcc_uls_json'
  | 'everycrs_json'
  | 'gov_wp_posts_json'
  | 'gsa_site_scanning_json'
  | 'va_facilities_json'
  | 'healthcare_marketplace_json'
  | 'cms_mrf_json'
  | 'medicaid_nadac_json'
  | 'usps_addresses_json'
  | 'carrier_tracking_json'
  | 'sba_dkan_json'
  | 'semantic_scholar_json'
  | 'unpaywall_json'
  | 'core_ac_json'
  | 'orcid_json'
  | 'ror_json'
  | 'dblp_json'
  | 'biorxiv_medrxiv_json'
  | 'nasa_ads_json'
  | 'nih_reporter_json'
  | 'nsf_awards_json'
  | 'doe_osti_json'
  | 'research_repo_pack_json'
  | 'datacite_json'
  | 'cisa_kev_json'
  | 'first_epss_json'
  | 'mitre_attack_index_json'
  | 'mitre_cwe_json'
  | 'cve_org_json'
  | 'vendor_csaf_json'
  | 'cert_transparency_json'
  | 'rdap_bootstrap_json'
  | 'rdap_json'
  | 'bgp_asn_ripe_json'
  | 'bitbucket_json'
  | 'sourceforge_json'
  | 'launchpad_json'
  | 'bugzilla_json'
  | 'jira_public_json'
  | 'wordpress_plugin_json'
  | 'open_vsx_json'
  | 'amo_addon_json'
  | 'artifact_hub_json'
  | 'ansible_galaxy_json'
  | 'puppet_forge_json'
  | 'apis_guru_json'
  | 'endoflife_json'
  | 'web_compat_json'
  | 'bundlephobia_json'
  | 'packagephobia_json'
  | 'ifixit_json'
  | 'cpsc_ebike_incidents_json'
  | 'reverb_listing_json'
  | 'reverb_search_json'
  | 'gs1_us_json'
  | 'open_icecat_json'
  | 'upcitemdb_json'
  | 'barcodelookup_json'
  | 'wikidata_gtin_sparql_json'
  | 'energy_star_json'
  | 'fcc_test_report_json'
  | 'tmdb_json'
  | 'tvmaze_json'
  | 'musicbrainz_json'
  | 'coverart_archive_json'
  | 'discogs_json'
  | 'podcast_index_json'
  | 'spotify_api_json'
  | 'spotify_oembed_json'
  | 'setlist_fm_json'
  | 'lastfm_json'
  | 'steam_store_json'
  | 'igdb_json'
  | 'nasdaq_data_link_json'
  | 'market_quotes_json'
  | 'sec_xbrl_frames_json'
  | 'ffiec_cdr_json'
  | 'youtube_data_api_json'
  | 'threads_api_json'
  | 'tumblr_api_json'
  | 'farcaster_hub_json'
  | 'nostr_relay_json'
  | 'product_hunt_json'
  | 'beehiiv_api_json';

export interface DeclarativeExtractSpec {
  commerceMode?: DeclarativeCommerceMode;
  jsonMode?: DeclarativeJsonMode;
  icimsPortal?: boolean;
  textMode?:
    | 'yaml_frontmatter_card'
    | 'ietf_rfc'
    | 'code_by_path'
    | 'git_patch'
    | 'plain_markdown'
    | 'html_document'
    | 'kml_placemarks'
    | 'fpds_atom_xml'
    | 'dailymed_spl_xml'
    | 'medlineplus_xml'
    | 'fueleconomy_xml'
    | 'usgs_water_rdb'
    | 'google_shopping_feed_xml'
    | 'product_feed_discovery_xml'
    | 'npr_pbs_rss_xml'
    | 'medium_xssi_json'
    | 'medium_rss_xml'
    | 'newsletter_rss_xml'
    | 'newswire_rss_xml'
    | 'javadoc_element_list_text'
    | 'chocolatey_xml'
    | 'edge_cloud_changelog_xml'
    | 'fhfa_hpi_csv'
    | 'public_share_csv'
    | 'boarddocs_text'
    | 'ir_portal_rss_xml'
    | 'company_newsroom_rss_xml'
    | 'ofac_sdn_xml'
    | 'ustr_301_rss_xml'
    | 'gao_rss_xml'
    | 'cbo_rss_xml'
    | 'everycrs_csv'
    | 'cms_hpt_txt'
    | 'cms_mrf_csv'
    | 'dblp_xml'
    | 'cisa_kev_csv'
    | 'mitre_attack_stix_bundle'
    | 'cisa_advisories_rss'
    | 'security_txt_text'
    | 'exploit_db_csv'
    | 'exploit_db_rss'
    | 'gerrit_json'
    | 'apis_guru_list_bounded'
    | 'web_compat_json'
    | 'web_compat_bounded'
    | 'opengtindb_text'
    | 'imdb_datasets_tsv'
    | 'fed_h15_csv';
  pathParam?: string;
  codeByPath?: DeclarativeCodeByPathSpec;
  xml?: DeclarativeXmlSpec;
  jsonSource?: 'raw' | 'inertia_data_page';
  wrapRootArrayAs?: string;
  unwrapFirstArrayElement?: boolean;
  rootPath?: string;
  rejectIfFieldTruthy?: string;
  requireFieldEquals?: { path: string; value: string };
  requireFields?: string[];
  requireAnyFields?: string[];
  requireVars?: string[];
  requireNonEmptyVars?: string[];
  vars?: Record<string, DeclarativeVarSpec>;
  titleTemplate?: string;
  titleFallbackTemplate?: string;
  descriptionVar?: string;
  descriptionTemplate?: string;
  authorVar?: string;
  publishedTimeVar?: string;
  onlyBodyAlreadyTitled?: boolean;
  bullets?: DeclarativeBulletSpec[];
  bodyVar?: string;
  sections?: DeclarativeSectionSpec[];
  linksVars?: string[];
  recordFields?: Record<string, string>;
}

export interface DeclarativeRouteSpec {
  match: DeclarativeMatchSpec;
  twin: DeclarativeTwinSpec;
  extract?: DeclarativeExtractSpec;
  dslV2?: Record<string, unknown>;
  uses?: string;
  params?: Record<string, string>;
  justification?: string;
}

export interface DeclarativeHtmlVarSpec {
  selector?: string;
  meta?: string;
  allMeta?: string;
  dlKey?: string;
  dlSelector?: string;
  jsonLdField?: string;
  jsonLdTypes?: string[];
  attr?: string;
  mode?: 'text' | 'html_to_md' | 'inner_html' | 'outer_html' | 'attr' | 'count' | 'table_md';
  join?: string;
  limit?: number;
  stripPrefix?: string;
  stripSuffix?: string;
  replaceAll?: DeclarativeReplaceSpec;
  requireHttps?: boolean;
  sliceMax?: number;
  default?: string;
  template?: string;
  whenVars?: string[];
  fallbackVar?: string;
}

export type DeclarativeHtmlMode =
  | 'dsl_v2'
  | 'dom'
  | 'embedded_json'
  | 'xml_items_table'
  | 'markdown_clean'
  | 'gist_files'
  | 'stackexchange_html'
  | 'reddit_shreddit'
  | 'icims_portal'
  | 'shopify_html'
  | 'woocommerce_html'
  | 'xenforo_html'
  | 'squarespace_html'
  | 'bigcommerce_html'
  | 'sfcc_html'
  | 'shopware_magento_html'
  | 'sram_docs_html'
  | 'bosch_help_html'
  | 'ukg_pro_html'
  | 'paylocity_html'
  | 'dover_html'
  | 'sitecore_jss_html'
  | 'giant_liv_html'
  | 'vtex_html'
  | 'sap_occ_html'
  | 'oracle_commerce_html'
  | 'hcl_wcs_html'
  | 'lightspeed_ecom_html'
  | 'algolia_html'
  | 'searchspring_html'
  | 'bazaarvoice_html'
  | 'powerreviews_html'
  | 'yotpo_html'
  | 'stockist_html'
  | 'storemapper_html'
  | 'storerocket_html'
  | 'yext_locator_html'
  | 'smartetailing_html'
  | 'khoros_html'
  | 'statuspage_html'
  | 'aem_html'
  | 'arc_xp_html'
  | 'townnews_blox_html'
  | 'ecwid_html'
  | 'big_cartel_html'
  | 'wix_stores_html'
  | 'square_online_html'
  | 'spree_solidus_html'
  | 'medusa_html'
  | 'saleor_html'
  | 'prestashop_html'
  | 'legacy_cart_html'
  | 'headless_commerce_html'
  | 'constructor_io_html'
  | 'bloomreach_discovery_html'
  | 'klevu_html'
  | 'coveo_html'
  | 'small_search_html'
  | 'okendo_html'
  | 'judgeme_html'
  | 'stamped_loox_junip_html'
  | 'trustpilot_html'
  | 'dealer_locator_pack_html'
  | 'bike_index_html'
  | 'specialized_html'
  | 'outdoor_retail_specs_html'
  | 'trailforks_mtb_html'
  | 'ebike_state_laws_html'
  | 'cpsc_ebike_battery_html'
  | 'freshdesk_portal_html'
  | 'intercom_help_html'
  | 'helpscout_docs_html'
  | 'kb_platform_pack_html'
  | 'servicenow_kb_html'
  | 'salesforce_knowledge_html'
  | 'confluence_public_html'
  | 'notion_public_site_html'
  | 'vanilla_forums_html'
  | 'classic_forum_pack_html'
  | 'modern_community_pack_html'
  | 'status_page_pack_html'
  | 'changelog_roadmap_html'
  | 'headless_cms_html'
  | 'hubspot_cms_html'
  | 'congress_gov_html'
  | 'regulations_gov_html'
  | 'courtlistener_html'
  | 'supremecourt_html'
  | 'uscode_house_html'
  | 'state_legislatures_html'
  | 'municode_html'
  | 'ecode360_html'
  | 'amlegal_html'
  | 'fec_html'
  | 'senate_lda_html'
  | 'sam_gov_html'
  | 'grants_gov_html'
  | 'fpds_sam_awards_html'
  | 'treasury_fiscal_html'
  | 'propublica_nonprofit_html'
  | 'irs_teos_html'
  | 'fdic_bankfind_html'
  | 'ncua_html'
  | 'cfpb_complaints_html'
  | 'opencorporates_html'
  | 'state_sos_html'
  | 'fred_html'
  | 'bls_html'
  | 'bea_html'
  | 'census_html'
  | 'eia_html'
  | 'usda_fdc_html'
  | 'college_scorecard_html'
  | 'nces_ipeds_html'
  | 'nppes_npi_html'
  | 'cms_data_html'
  | 'dailymed_html'
  | 'medlineplus_html'
  | 'cdc_wonder_html'
  | 'hrsa_samhsa_html'
  | 'fmcsa_safer_html'
  | 'faa_registry_html'
  | 'bts_transtats_html'
  | 'transitland_html'
  | 'auto_dealer_html'
  | 'weather_gov_html'
  | 'noaa_ncei_html'
  | 'noaa_tides_html'
  | 'epa_echo_html'
  | 'airnow_html'
  | 'nps_html'
  | 'recreation_gov_html'
  | 'openstreetmap_html'
  | 'uspto_patentsview_html'
  | 'uspto_tsdr_html'
  | 'uspto_ppubs_html'
  | 'copyright_office_html'
  | 'loc_gov_html'
  | 'chronicling_america_html'
  | 'national_archives_html'
  | 'dpla_html'
  | 'smithsonian_open_access_html'
  | 'home_depot_lowes_html'
  | 'electronics_retail_specs_html'
  | 'home_goods_jsonld_html'
  | 'auto_parts_fitment_html'
  | 'hardware_farm_specs_html'
  | 'brightspot_html'
  | 'gannett_usatoday_html'
  | 'wp_vip_newspack_html'
  | 'nyt_html'
  | 'npr_pbs_html'
  | 'ap_news_html'
  | 'medium_html'
  | 'newsletter_archives_html'
  | 'newswire_html'
  | 'podcasts_apple_html'
  | 'vimeo_html'
  | 'wistia_html'
  | 'brightcove_html'
  | 'jwplayer_html'
  | 'twitch_kick_html'
  | 'rumble_odysee_html'
  | 'usajobs_html'
  | 'midmarket_career_html'
  | 'hourly_smb_ats_html'
  | 'enterprise_ats_full_html'
  | 'tech_job_boards_jsonld_html'
  | 'state_workforce_boards_html'
  | 'deps_dev_html'
  | 'docs_rs_html'
  | 'readthedocs_sphinx_html'
  | 'javadoc_dokka_html'
  | 'cran_html'
  | 'cocoapods_html'
  | 'chocolatey_html'
  | 'snapcraft_html'
  | 'repology_html'
  | 'mcp_directory_html'
  | 'api_docs_portal_html'
  | 'kaggle_html'
  | 'replicate_html'
  | 'civitai_html'
  | 'edge_cloud_changelog_html'
  | 'eventbrite_html'
  | 'ticketmaster_html'
  | 'meetup_luma_html'
  | 'bbb_html'
  | 'county_assessor_html'
  | 'hud_fhfa_html'
  | 'mlb_statsapi_html'
  | 'nhl_api_html'
  | 'strava_segments_html'
  | 'slideshare_html'
  | 'speakerdeck_html'
  | 'public_share_html'
  | 'typeform_html'
  | 'jotform_html'
  | 'booking_html'
  | 'civicplus_agenda_html'
  | 'courseleaf_courses_html'
  | 'chambermaster_html'
  | 'schema_recipe_html'
  | 'schema_event_html'
  | 'schema_localbusiness_html'
  | 'job_boards_jsonld_html'
  | 'laserfiche_missing_repo_html'
  | 'costco_sams_club_html'
  | 'dining_reservations_html'
  | 'target_html'
  | 'ncaa_espn_html'
  | 'finra_brokercheck_html'
  | 'pacer_case_locator_html'
  | 'state_court_portals_html'
  | 'govdelivery_html'
  | 'municipal_cms_html'
  | 'boarddocs_html'
  | 'civicclerk_html'
  | 'primegov_html'
  | 'agenda_portal_html'
  | 'accela_html'
  | 'tyler_energov_html'
  | 'opengov_html'
  | 'public_bid_html'
  | 'arcgis_hub_html'
  | 'junar_tyler_html'
  | 'finalsite_html'
  | 'blackboard_wcm_html'
  | 'edlio_thrillshare_html'
  | 'acalog_html'
  | 'coursedog_html'
  | 'canvas_public_html'
  | 'edx_coursera_html'
  | 'schema_course_html'
  | 'neogov_html'
  | 'bullhorn_portal_html'
  | 'taleo_full_html'
  | 'paradox_olivia_html'
  | 'staffing_ats_pack_html'
  | 'smb_ats_full_html'
  | 'edu_job_boards_html'
  | 'healthcare_careers_html'
  | 'schema_recipe_html'
  | 'schema_event_html'
  | 'schema_localbusiness_html'
  | 'schema_vehicle_html'
  | 'schema_faq_howto_html'
  | 'schema_dataset_html'
  | 'schema_software_app_html'
  | 'schema_medical_html'
  | 'chambermaster_growthzone_html'
  | 'wild_apricot_html'
  | 'association_ams_html'
  | 'runsignup_html'
  | 'bikereg_usacycling_html'
  | 'race_results_pack_html'
  | 'lemmy_html'
  | 'peertube_html'
  | 'fediverse_pack_html'
  | 'appfolio_listings_html'
  | 'pm_listing_widgets_html'
  | 'multifamily_portals_html'
  | 'idx_broker_showcase_html'
  | 'popmenu_html'
  | 'bentobox_html'
  | 'square_toast_menu_html'
  | 'schema_menu_html'
  | 'q4_ir_html'
  | 'ir_portal_pack_html'
  | 'company_newsrooms_html'
  | 'shopify_storefront_graphql_html'
  | 'shopify_hydrogen_html'
  | 'recharge_bold_subscriptions_html'
  | 'shopify_filter_apps_html'
  | 'rebuy_searchanise_html'
  | 'aftership_tracking_html'
  | 'branded_tracking_pack_html'
  | 'gorgias_reamaze_html'
  | 'klaviyo_attentive_forms_html'
  | 'usitc_hts_html'
  | 'cbp_cross_html'
  | 'census_foreign_trade_html'
  | 'ustr_301_html'
  | 'trade_gov_csl_html'
  | 'ofac_html'
  | 'bis_entity_list_html'
  | 'import_alerts_fda_aphis_html'
  | 'dol_enforcement_html'
  | 'osha_establishment_html'
  | 'nlrb_cases_html'
  | 'eeoc_litigation_html'
  | 'ftc_cases_html'
  | 'fcc_ecfs_html'
  | 'fcc_uls_html'
  | 'ferc_nrc_dockets_html'
  | 'financial_regulators_html'
  | 'oversight_gov_html'
  | 'gao_reports_html'
  | 'cbo_html'
  | 'everycrs_html'
  | 'gov_wp_newsroom_html'
  | 'gsa_site_scanning_html'
  | 'va_facilities_html'
  | 'healthcare_gov_html'
  | 'cms_price_transparency_html'
  | 'medicaid_nadac_html'
  | 'usps_docs_html'
  | 'sba_dsbs_loans_html'
  | 'semantic_scholar_html'
  | 'unpaywall_html'
  | 'core_ac_html'
  | 'orcid_html'
  | 'ror_html'
  | 'dblp_html'
  | 'biorxiv_medrxiv_html'
  | 'nasa_ads_html'
  | 'nih_reporter_html'
  | 'nsf_awards_html'
  | 'doe_osti_html'
  | 'research_repo_pack_html'
  | 'datacite_html'
  | 'ssrn_nber_html'
  | 'cisa_kev_html'
  | 'mitre_attack_html'
  | 'mitre_cwe_capec_html'
  | 'cve_org_html'
  | 'cisa_advisories_html'
  | 'exploit_db_html'
  | 'cert_transparency_html'
  | 'bgp_he_html'
  | 'bitbucket_html'
  | 'sourceforge_launchpad_html'
  | 'bugzilla_html'
  | 'jira_public_html'
  | 'wordpress_plugin_html'
  | 'vscode_marketplace_html'
  | 'chrome_web_store_html'
  | 'artifact_hub_html'
  | 'puppet_forge_html'
  | 'apis_guru_html'
  | 'endoflife_html'
  | 'caniuse_html'
  | 'bundle_packagephobia_html'
  | 'fox_ridefox_html'
  | 'park_tool_html'
  | 'ifixit_html'
  | 'ebike_drive_systems_html'
  | 'specialized_turbo_support_html'
  | 'bicycle_tire_specs_html'
  | 'wheel_hub_specs_html'
  | 'bicycle_brake_docs_html'
  | 'suspension_cockpit_compat_html'
  | 'cargo_ebike_oems_html'
  | 'us_ebike_oems_html'
  | 'qbp_frame_brands_html'
  | 'mtb_geometry_brands_html'
  | 'geometrygeeks_99spokes_html'
  | 'sheldon_brown_html'
  | 'ul_product_iq_html'
  | 'e_bike_state_laws_html'
  | 'cpsc_ebike_incidents_html'
  | 'pinkbike_buysell_html'
  | 'used_bikes_shopify_html'
  | 'bicycle_blue_book_html'
  | 'back_market_swappa_html'
  | 'peer_resale_fashion_html'
  | 'local_classifieds_html'
  | 'creator_digital_stores_html'
  | 'chairish_1stdibs_html'
  | 'gs1_us_html'
  | 'open_icecat_html'
  | 'upcitemdb_barcodelookup_html'
  | 'open_product_wikidata_html'
  | 'energy_star_html'
  | 'fcc_test_report_html'
  | 'fcc_id_html'
  | 'prop65_warnings_html'
  | 'tmdb_html'
  | 'imdb_datasets_html'
  | 'tvmaze_html'
  | 'musicbrainz_html'
  | 'discogs_html'
  | 'podcast_index_html'
  | 'spotify_html'
  | 'setlist_lastfm_html'
  | 'steam_store_html'
  | 'igdb_html'
  | 'bandcamp_html'
  | 'genius_lyrics_html'
  | 'fed_h15_html'
  | 'msrb_emma_html'
  | 'ffiec_cdr_html'
  | 'threads_html'
  | 'tumblr_html'
  | 'farcaster_html'
  | 'nostr_njump_html'
  | 'product_hunt_html'
  | 'substack_notes_html'
  | 'patreon_public_html';

export interface DeclarativeHtmlRouteSpec {
  id?: string;
  match?: DeclarativeMatchSpec;
  requireHtmlSubstrings?: string[];
  mode?: DeclarativeHtmlMode;
  uses?: string;
  params?: Record<string, string>;
  justification?: string;
  cleanPreset?: 'ietf_rfc' | 'mediawiki' | 'jsr_Tabs';
  scriptId?: string;
  dataAttr?: string;
  extract?: DeclarativeExtractSpec;
  xml?: DeclarativeXmlSpec;
  vars?: Record<string, DeclarativeHtmlVarSpec>;
  requireNonEmptyVars?: string[];
  titleTemplate?: string;
  descriptionVar?: string;
  authorVar?: string;
  publishedTimeVar?: string;
  bullets?: DeclarativeBulletSpec[];
  bodyVar?: string;
  includeCurrentMdSectionHeading?: string;
  itemSelector?: string;
  itemLimit?: number;
  itemVars?: Record<string, DeclarativeHtmlVarSpec>;
  columns?: DeclarativeTableColumn[];
  itemHeadingTemplate?: string;
  itemBodyVar?: string;
  linkVar?: string;
  dslV2?: Record<string, unknown>;
}

export interface DeclarativeAdapterManifest {
  id: string;
  name: string;
  category: AdapterCategory;
  description: string;
  domains: string[];
  universalEngine?: boolean;
  hashRoutes?: boolean;
  exampleUrls: string[];
  auth_mode?: AdapterAuthMode;
  requires_page_key_opt_in?: boolean;
  user_agent_profile?: string;
  min_interval_ms?: number;
  max_cache_ttl_ms?: number;
  max_concurrent?: number;
  strict_robots?: boolean;
  detect_only?: DeclarativeDetectOnlySpec;
  dsl?: 1 | 2;
  dslV2?: Record<string, unknown>;
  uses?: string;
  params?: Record<string, string>;
  justification?: string;
  match?: DeclarativeMatchSpec;
  twin?: DeclarativeTwinSpec;
  extract?: DeclarativeExtractSpec;
  routes?: DeclarativeRouteSpec[];
  htmlRoutes?: DeclarativeHtmlRouteSpec[];
  catalog?: DeclarativeCatalogConfig;
}

export interface CompiledManifestBundle {
  version: number;
  manifests: DeclarativeAdapterManifest[];
}

export function matchesApprovedWildcard(rawWildcard: string, rawCandidate: string): boolean {
  return callCoreWasm<{ ok: boolean }>('matches_approved_wildcard', {
    wildcard: String(rawWildcard ?? ''),
    candidate: String(rawCandidate ?? ''),
  }).ok;
}

export function matchDeclarativeRoute(
  match: DeclarativeMatchSpec,
  ctx: TwinMatchContext | { url: URL; host: string; path: string; parts: string[] },
): Record<string, string> | null {
  const res = callCoreWasm<{ ok: boolean; params?: Record<string, string> }>('match_declarative_route', {
    match,
    url: ctx.url.toString(),
  });
  return res.ok && res.params ? res.params : null;
}

export function isSafeDeclarativeTwinUrl(fetchUrl: string): boolean {
  if (typeof fetchUrl !== 'string' || !fetchUrl) return false;
  return callCoreWasm<{ ok: boolean }>('is_safe_twin_url', { url: fetchUrl }).ok;
}

const defaultHtmlFragmentToMd: HtmlFragmentConverter = (frag: string, base?: string) => {
  const res = callCoreWasm<{ markdown: string; links: string[] }>('extract_html', {
    html: `<!doctype html><html><body>${String(frag ?? '')}</body></html>`,
    baseUrl: String(base ?? ''),
    onlyMainContent: false,
    includeImages: true,
  });
  return { markdown: res.markdown ?? '', links: res.links ?? [] };
};

function sanitizeMetaWasm(text: string, maxLen: number): string {
  return callCoreWasm<{ out: string }>('sanitize_meta', { text: String(text ?? ''), maxLen }).out;
}

function formatCommerceTwinDoc(
  mode: DeclarativeCommerceMode,
  rawBody: string,
  origUrl: string,
  htmlToMd: HtmlFragmentConverter = defaultHtmlFragmentToMd,
  twinFetchUrl?: string,
): TwinFormattedDoc | null {
  let commDoc: TwinFormattedDoc | null = null;
  switch (mode) {
    case 'shopify_product':
      commDoc = enrichShopifyProductFromJson({ rawJson: rawBody, productUrl: origUrl, htmlToMd, isAjaxJs: false });
      break;
    case 'shopify_product_js':
      commDoc = enrichShopifyProductFromJson({ rawJson: rawBody, productUrl: origUrl, htmlToMd, isAjaxJs: true });
      break;
    case 'shopify_catalog_page':
      commDoc = formatShopifyProductsFeedTwin(
        rawBody,
        origUrl,
        twinFetchUrl ? { twinUrl: twinFetchUrl } : undefined,
      );
      break;
    case 'woocommerce_catalog_page':
      commDoc = formatWcStoreApiListTwin(
        rawBody,
        origUrl,
        twinFetchUrl && twinFetchUrl !== origUrl ? twinFetchUrl : undefined,
      );
      break;
    case 'woocommerce_product':
      commDoc = formatWcStoreApiProductTwin(rawBody, origUrl, htmlToMd);
      break;
    case 'squarespace_json':
      commDoc = formatSquarespaceCommerceJson(rawBody, origUrl);
      break;
    case 'bigcommerce_sitemap':
      commDoc = formatBigCommerceXmlSitemap(rawBody, origUrl);
      break;
    case 'sfcc_variation':
      commDoc = formatSfccProductVariationJson(rawBody, origUrl);
      break;
    case 'magento2_render_info':
      commDoc = formatMagento2RenderInfoJson(rawBody, origUrl);
      break;
    case 'vtex_product':
    case 'sap_occ_product':
    case 'oracle_commerce_product':
    case 'hcl_wcs_product':
    case 'lightspeed_ecom_json':
    case 'ecwid_v3_json':
    case 'big_cartel_json':
    case 'spree_solidus_json':
    case 'medusa_product':
    case 'saleor_graphql':
    case 'prestashop_quickview':
      commDoc = formatWave2aCommerceMode(mode, rawBody, origUrl);
      break;
  }
  if (!commDoc) return null;
  return {
    ...commDoc,
    title: sanitizeMetaWasm(commDoc.title, 400),
    ...(commDoc.description ? { description: sanitizeMetaWasm(commDoc.description, 600) } : {}),
    ...(commDoc.author ? { author: sanitizeMetaWasm(commDoc.author, 240) } : {}),
    ...(commDoc.publishedTime ? { publishedTime: sanitizeMetaWasm(commDoc.publishedTime, 120) } : {}),
    ...(commDoc.links ? { links: commDoc.links.filter((l) => isSafeDeclarativeTwinUrl(l.trim())) } : {}),
  };
}

export function formatJsonWithExtractSpec(
  rawBody: string,
  ext: DeclarativeExtractSpec,
  params: Record<string, string>,
  origUrl: string,
  htmlToMd?: HtmlFragmentConverter,
): TwinFormattedDoc | null {
  if (ext?.commerceMode) {
    return formatCommerceTwinDoc(ext.commerceMode, String(rawBody ?? ''), String(origUrl ?? ''), htmlToMd);
  }
  const res = callCoreWasmRaw<{ ok: boolean; doc?: TwinFormattedDoc }>(
    'format_json_extract_spec',
    {
      extract: ext,
      params: params ?? {},
      origUrl: String(origUrl ?? ''),
    },
    String(rawBody ?? ''),
  );
  return res.ok && res.doc ? res.doc : null;
}

export function validateDeclarativeManifestObject(m: DeclarativeAdapterManifest): DeclarativeAdapterManifest {
  if (!m || typeof m !== 'object' || Array.isArray(m)) {
    throw new Error('Declarative manifest root must be an object');
  }
  if (m.catalog !== undefined) {
    if (!m.catalog || typeof m.catalog !== 'object' || Array.isArray(m.catalog)) {
      throw new Error(`[${String(m.id ?? 'unknown')}] catalog must be a valid object`);
    }
    if (typeof m.catalog.platform !== 'string' || !VALID_CATALOG_PLATFORMS.has(m.catalog.platform)) {
      throw new Error(
        `[${String(m.id ?? 'unknown')}] unsupported catalog.platform "${String((m.catalog as { platform?: unknown }).platform)}" (expected "shopify" or "woocommerce")`,
      );
    }
  }
  const res = callCoreWasm<{ ok: boolean; error?: string; manifest?: DeclarativeAdapterManifest }>('validate_manifest', {
    raw: JSON.stringify(m),
    isJson: true,
  });
  if (!res.ok || !res.manifest) {
    throw new Error(res.error || 'Invalid declarative manifest');
  }
  return res.manifest;
}

export function parseDeclarativeManifest(input: DeclarativeAdapterManifest | string): DeclarativeAdapterManifest {
  if (typeof input !== 'string') {
    return validateDeclarativeManifestObject(input);
  }
  const res = callCoreWasm<{ ok: boolean; error?: string; manifest?: DeclarativeAdapterManifest }>('validate_manifest', {
    raw: input,
    isJson: false,
  });
  if (!res.ok || !res.manifest) {
    throw new Error(res.error || 'Invalid declarative YAML manifest');
  }
  return res.manifest;
}

interface ResolvedTwinWasmPayload {
  matched: boolean;
  id?: string;
  adapterId?: string;
  fetchUrl?: string;
  fallbackFetchUrl?: string;
  companion?: TwinCompanion;
  kind?: 'json' | 'text';
  accept?: string;
  rawAccept?: string;
  method?: string;
  requestBody?: string;
  contentType?: string;
  headers?: Record<string, string>;
  maxBytes?: number;
  commerceMode?: DeclarativeCommerceMode;
  requiresPageKeyOptIn?: boolean;
  authMode?: AdapterAuthMode;
  userAgentProfile?: string;
  minIntervalMs?: number;
  maxCacheTtlMs?: number;
  maxConcurrent?: number;
  strictRobots?: boolean;
  allowCrossOriginRedirects?: boolean;
  allowTruncatedStream?: boolean;
}

function buildTwinFromResolvedWasm(
  resolved: ResolvedTwinWasmPayload,
  fallbackId: string,
  selector: { adapterId: string } | { manifest: DeclarativeAdapterManifest },
  reqUrl: string,
  allowPageKeyTwins: boolean,
): SiteExtractorTwin | null {
  if (!resolved.matched || !resolved.fetchUrl || !resolved.kind) return null;
  return {
    id: resolved.id || fallbackId,
    fetchUrl: resolved.fetchUrl,
    ...(resolved.fallbackFetchUrl ? { fallbackFetchUrl: resolved.fallbackFetchUrl } : {}),
    ...(resolved.companion?.fetchUrl && resolved.companion.intoField
      ? { companion: resolved.companion }
      : {}),
    kind: resolved.kind,
    accept:
      resolved.rawAccept || resolved.accept || (resolved.kind === 'json' ? 'application/json' : 'text/plain'),
    ...(resolved.method ? { method: resolved.method } : {}),
    ...(resolved.requestBody ? { requestBody: resolved.requestBody } : {}),
    ...(resolved.contentType ? { contentType: resolved.contentType } : {}),
    ...(resolved.headers && Object.keys(resolved.headers).length > 0 ? { headers: resolved.headers } : {}),
    maxBytes:
      typeof resolved.maxBytes === 'number' && resolved.maxBytes > 0
        ? resolved.maxBytes
        : resolved.kind === 'json'
          ? 2 * 1024 * 1024
          : 4 * 1024 * 1024,
    ...(resolved.requiresPageKeyOptIn ? { requiresPageKeyOptIn: true } : {}),
    ...(resolved.authMode ? { authMode: resolved.authMode } : {}),
    ...(resolved.userAgentProfile ? { userAgentProfile: resolved.userAgentProfile } : {}),
    ...(typeof resolved.minIntervalMs === 'number' && resolved.minIntervalMs > 0
      ? { minIntervalMs: resolved.minIntervalMs }
      : {}),
    ...(typeof resolved.maxCacheTtlMs === 'number' && resolved.maxCacheTtlMs > 0
      ? { maxCacheTtlMs: resolved.maxCacheTtlMs }
      : {}),
    ...(typeof resolved.maxConcurrent === 'number' && resolved.maxConcurrent > 0
      ? { maxConcurrent: resolved.maxConcurrent }
      : {}),
    ...(resolved.strictRobots ? { strictRobots: true } : {}),
    ...(resolved.allowCrossOriginRedirects ? { allowCrossOriginRedirects: true } : {}),
    ...(resolved.allowTruncatedStream ? { allowTruncatedStream: true } : {}),
    formatTwin: (rawBody: string, originalUrl: string, htmlToMd: HtmlFragmentConverter) => {
      if (resolved.commerceMode) {
        return formatCommerceTwinDoc(
          resolved.commerceMode,
          String(rawBody ?? ''),
          String(originalUrl || reqUrl),
          htmlToMd,
          resolved.fetchUrl,
        );
      }
      const fmt = callCoreWasmRaw<{ ok: boolean; doc?: TwinFormattedDoc }>(
        'manifest_format_twin',
        {
          ...selector,
          url: reqUrl,
          origUrl: String(originalUrl || reqUrl),
          allowPageKeyTwins,
        },
        String(rawBody ?? ''),
      );
      return fmt.ok && fmt.doc ? fmt.doc : null;
    },
  };
}

export function resolveBuiltInDeclarativeTwinFast(reqUrl: string, allowPageKeyTwins = true): SiteExtractorTwin | null {
  const resolved = callCoreWasm<ResolvedTwinWasmPayload>('resolve_twin', {
    url: reqUrl,
    allowPageKeyTwins,
  });
  const targetId = resolved.adapterId || resolved.id;
  if (!resolved.matched || !targetId) return null;
  return buildTwinFromResolvedWasm(resolved, targetId, { adapterId: targetId }, reqUrl, allowPageKeyTwins);
}

function buildAdapterFromValidatedManifest(manifest: DeclarativeAdapterManifest, isBuiltIn: boolean): SiteAdapter {
  const hasRoutes = Boolean(
    (manifest.routes && manifest.routes.length > 0) ||
      (manifest.match && manifest.twin && (manifest.extract || manifest.dslV2 || manifest.uses)),
  );
  const hasHtmlRoutes = Boolean(manifest.htmlRoutes && manifest.htmlRoutes.length > 0);
  const catalogSpec = manifest.catalog ? buildDeclarativeCatalogSpec(manifest.catalog) : undefined;

  const manifestSelector = isBuiltIn ? { adapterId: manifest.id } : { manifest };

  const isPageKeyManifest = Boolean(
    manifest.requires_page_key_opt_in ||
      manifest.auth_mode === 'page-key' ||
      manifest.twin?.requires_page_key_opt_in ||
      manifest.twin?.auth_mode === 'page-key' ||
      manifest.routes?.some((r) => Boolean(r.twin?.requires_page_key_opt_in || r.twin?.auth_mode === 'page-key')),
  );

  return {
    id: manifest.id,
    name: manifest.name,
    category: manifest.category,
    description: manifest.description,
    domains: [...manifest.domains],
    ...(manifest.universalEngine ? { universalEngine: true } : {}),
    exampleUrls: [...manifest.exampleUrls],
    ...(manifest.auth_mode ? { authMode: manifest.auth_mode } : {}),
    ...(isPageKeyManifest ? { requiresPageKeyOptIn: true } : {}),
    ...(manifest.user_agent_profile ? { userAgentProfile: manifest.user_agent_profile } : {}),
    ...(typeof manifest.min_interval_ms === 'number' && manifest.min_interval_ms > 0
      ? { minIntervalMs: manifest.min_interval_ms }
      : {}),
    ...(typeof manifest.max_cache_ttl_ms === 'number' && manifest.max_cache_ttl_ms > 0
      ? { maxCacheTtlMs: manifest.max_cache_ttl_ms }
      : {}),
    ...(typeof manifest.max_concurrent === 'number' && manifest.max_concurrent > 0
      ? { maxConcurrent: manifest.max_concurrent }
      : {}),
    ...(manifest.strict_robots ? { strictRobots: true } : {}),
    ...(manifest.detect_only ? { detectOnly: manifest.detect_only } : {}),
    ...(hasRoutes
      ? {
          resolveTwin(ctx: TwinMatchContext): SiteExtractorTwin | null {
            const reqUrl = ctx.url.toString();
            const allowPageKeyTwins = ctx.allowPageKeyTwins !== false;
            const resolved = callCoreWasm<ResolvedTwinWasmPayload>('manifest_resolve_twin', {
              ...manifestSelector,
              url: reqUrl,
              allowPageKeyTwins,
            });
            return buildTwinFromResolvedWasm(resolved, manifest.id, manifestSelector, reqUrl, allowPageKeyTwins);
          },
        }
      : {}),
    ...(hasHtmlRoutes
      ? {
          hasHtmlRouteForUrl(u: URL): boolean {
            const host = u.hostname.toLowerCase();
            const path = u.pathname;
            return manifest.htmlRoutes!.some((hr) => {
              const m = hr.match;
              if (!m) return true;
              if (m.hosts && m.hosts.length > 0 && !m.hosts.some((h) => h.toLowerCase() === host)) {
                return false;
              }
              if (m.pathEquals && m.pathEquals.length > 0 && !m.pathEquals.includes(path)) {
                return false;
              }
              if (m.pathPrefix && !path.startsWith(m.pathPrefix)) {
                return false;
              }
              return true;
            });
          },
          extractHtml(ctx: HtmlExtractContext): PostFetchSiteResult | null {
            const ext = callCoreWasmRawMetaPair<{ ok: boolean; result?: PostFetchSiteResult }>(
              'manifest_extract_html',
              {
                ...manifestSelector,
                baseUrl: String(ctx.baseUrl || ctx.url.toString()),
              },
              String(ctx.rawHtml ?? ''),
              String(ctx.currentMd ?? ''),
            );
            return ext.ok && ext.result && ext.result.markdown.trim() ? ext.result : null;
          },
        }
      : {}),
    ...(catalogSpec ? { catalog: catalogSpec } : {}),
  };
}

export function compileDeclarativeAdapter(manifestOrYaml: DeclarativeAdapterManifest | string): SiteAdapter {
  const manifest = parseDeclarativeManifest(manifestOrYaml);
  return buildAdapterFromValidatedManifest(manifest, false);
}

export function compileValidatedManifestSet(manifests: readonly DeclarativeAdapterManifest[]): SiteAdapter[] {
  const validatedList: DeclarativeAdapterManifest[] = [];
  for (const raw of manifests) {
    validatedList.push(validateDeclarativeManifestObject(raw));
  }
  const setRes = callCoreWasm<{ ok: boolean; error?: string }>('validate_manifest_set', {
    manifests: validatedList,
  });
  if (!setRes.ok) {
    throw new Error(setRes.error || 'Manifest set validation failed');
  }
  return validatedList.map((m) => buildAdapterFromValidatedManifest(m, true));
}

const COMPILED_BUNDLE = compiledBundleJson as unknown as CompiledManifestBundle;

export const DECLARATIVE_SITE_ADAPTERS: readonly SiteAdapter[] = (COMPILED_BUNDLE.manifests ?? []).map((m) =>
  buildAdapterFromValidatedManifest(m, true),
);
