#!/usr/bin/env node
/**
 * Canonical Declarative YAML Manifest Compiler (`hub/scripts/compile-manifests.mjs`).
 *
 * Parses all contributor `#`-commented `.yaml` manifests in `internal/extract/manifests/*.yaml`
 * using the single vetted `yaml` 1.2 Core parser (`maxAliasCount: 0, merge: false, uniqueKeys: true`),
 * enforces strict ASCII-only exact schema keys (eliminating Go-vs-TS YAML/JSON parser differentials — R6-H5/M8),
 * enforces M2 host-claim & duplicate-ID guards, and writes deterministic `internal/extract/manifests/compiled.json`
 * embedded by both TypeScript and Go (`//go:embed manifests/compiled.json`).
 */

import { existsSync, mkdirSync, readdirSync, readFileSync, writeFileSync } from 'node:fs';
import { dirname, join, resolve } from 'node:path';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { gzipSync } from 'node:zlib';
import { isAlias, isMap, isPair, isScalar, isSeq, LineCounter, parseDocument } from 'yaml';
import {
  buildYamlAstLocationIndex,
  discoverManifestFiles,
  formatDidYouMean,
  formatLocPrefix,
  generateAdapterSchemaObject,
  loadInventoryIndex,
  PURE_DATA_HTML_MODES,
  renderAdapterReadme,
  scopeDisplayName,
  VALID_CHARSETS,
  VALID_COMMERCE_MODES,
  VALID_JSON_MODES,
  VALID_PARAM_TRANSFORMS,
  VALID_TEXT_MODES,
  VALID_UNIVERSAL_ENGINES,
  VALID_V1_FORMATS,
  validateDslV2Spec,
  validateManifestTemplateLiteralsJs,
  validateRouteUsesSpec,
} from './adapter-schema-and-docs.mjs';

export {
  buildYamlAstLocationIndex,
  discoverManifestFiles,
  formatDidYouMean,
  generateAdapterSchemaObject,
  PURE_DATA_HTML_MODES,
  renderAdapterReadme,
  VALID_COMMERCE_MODES,
  VALID_JSON_MODES,
  VALID_TEXT_MODES,
  VALID_UNIVERSAL_ENGINES,
};

const hubRoot = process.env.EDGEFETCH_HUB_ROOT
  ? resolve(process.env.EDGEFETCH_HUB_ROOT)
  : resolve(dirname(fileURLToPath(import.meta.url)), '..');
const repoRoot = resolve(hubRoot, '..');
const manifestsDir = join(repoRoot, 'internal', 'extract', 'manifests');
const outPath = join(manifestsDir, 'compiled.json');
const outGzipPath = join(manifestsDir, 'compiled.json.gz');
const schemaOutPath = join(repoRoot, 'docs', 'adapters', 'adapter.schema.json');

function deterministicGzip(utf8Str) {
  const gz = Buffer.from(gzipSync(Buffer.from(utf8Str, 'utf8'), { level: 9, mtime: 0 }));
  if (gz.length >= 10) {
    gz[9] = 255; // RFC 1952 OS=255 (unknown) for byte-identical cross-OS output
  }
  return gz;
}
// Hub-local copy the Worker imports (gitignored). A hub-only checkout (the Deploy to Cloudflare button clones just
// hub/) has no internal/, so scripts/prepare-deploy.mjs fetches this file from the signed release instead.
const hubGeneratedPath = join(hubRoot, 'src', 'generated', 'compiled.json');

function syncHubGeneratedCopy(canonicalJson) {
  const existing = existsSync(hubGeneratedPath) ? readFileSync(hubGeneratedPath, 'utf8').replace(/\r\n/g, '\n') : '';
  if (existing !== canonicalJson) {
    mkdirSync(dirname(hubGeneratedPath), { recursive: true });
    writeFileSync(hubGeneratedPath, canonicalJson, 'utf8');
  }
}
const checkOnly = process.argv.includes('--check');

const VALID_ID_RE = /^[a-z0-9][a-z0-9_-]{0,63}$/;
const VALID_CATEGORIES = new Set([
  'developer',
  'genai',
  'jobs',
  'finance',
  'public-records',
  'research-health',
  'commerce-social',
]);
export const VALID_AUTH_MODES = new Set(['pub', 'page-key', 'key', 'html', 'detect-only']);
export const VALID_CATALOG_PLATFORMS = new Set(['shopify', 'woocommerce']);
export const VALID_HTML_MODES = new Set([
  'dsl_v2',
  'dom',
  'embedded_json',
  'xml_items_table',
  'markdown_clean',
  'gist_files',
  'stackexchange_html',
  'reddit_shreddit',
  'icims_portal',
  'shopify_html',
  'woocommerce_html',
  'xenforo_html',
  'squarespace_html',
  'bigcommerce_html',
  'sfcc_html',
  'shopware_magento_html',
  'sram_docs_html',
  'bosch_help_html',
  'ukg_pro_html',
  'paylocity_html',
  'dover_html',
  'sitecore_jss_html',
  'giant_liv_html',
  'vtex_html',
  'sap_occ_html',
  'oracle_commerce_html',
  'hcl_wcs_html',
  'lightspeed_ecom_html',
  'algolia_html',
  'searchspring_html',
  'bazaarvoice_html',
  'powerreviews_html',
  'yotpo_html',
  'stockist_html',
  'storemapper_html',
  'storerocket_html',
  'yext_locator_html',
  'smartetailing_html',
  'khoros_html',
  'statuspage_html',
  'aem_html',
  'arc_xp_html',
  'townnews_blox_html',
  'ecwid_html',
  'big_cartel_html',
  'wix_stores_html',
  'square_online_html',
  'spree_solidus_html',
  'medusa_html',
  'saleor_html',
  'prestashop_html',
  'legacy_cart_html',
  'headless_commerce_html',
  'constructor_io_html',
  'bloomreach_discovery_html',
  'klevu_html',
  'coveo_html',
  'small_search_html',
  'okendo_html',
  'judgeme_html',
  'stamped_loox_junip_html',
  'dealer_locator_pack_html',
  'bike_index_html',
  'specialized_html',
  'outdoor_retail_specs_html',
  'trailforks_mtb_html',
  'ebike_state_laws_html',
  'cpsc_ebike_battery_html',
  'freshdesk_portal_html',
  'intercom_help_html',
  'helpscout_docs_html',
  'kb_platform_pack_html',
  'servicenow_kb_html',
  'salesforce_knowledge_html',
  'confluence_public_html',
  'notion_public_site_html',
  'vanilla_forums_html',
  'classic_forum_pack_html',
  'modern_community_pack_html',
  'status_page_pack_html',
  'changelog_roadmap_html',
  'headless_cms_html',
  'hubspot_cms_html',
  'congress_gov_html',
  'regulations_gov_html',
  'courtlistener_html',
  'supremecourt_html',
  'uscode_house_html',
  'state_legislatures_html',
  'municode_html',
  'ecode360_html',
  'amlegal_html',
  'fec_html',
  'senate_lda_html',
  'sam_gov_html',
  'grants_gov_html',
  'fpds_sam_awards_html',
  'treasury_fiscal_html',
  'propublica_nonprofit_html',
  'irs_teos_html',
  'fdic_bankfind_html',
  'ncua_html',
  'cfpb_complaints_html',
  'opencorporates_html',
  'state_sos_html',
  'fred_html',
  'bls_html',
  'bea_html',
  'census_html',
  'eia_html',
  'usda_fdc_html',
  'college_scorecard_html',
  'nces_ipeds_html',
  'nppes_npi_html',
  'cms_data_html',
  'dailymed_html',
  'medlineplus_html',
  'cdc_wonder_html',
  'hrsa_samhsa_html',
  'fmcsa_safer_html',
  'bts_transtats_html',
  'transitland_html',
  'auto_dealer_html',
  'weather_gov_html',
  'noaa_ncei_html',
  'noaa_tides_html',
  'epa_echo_html',
  'airnow_html',
  'nps_html',
  'recreation_gov_html',
  'openstreetmap_html',
  'uspto_patentsview_html',
  'uspto_tsdr_html',
  'uspto_ppubs_html',
  'copyright_office_html',
  'loc_gov_html',
  'chronicling_america_html',
  'national_archives_html',
  'dpla_html',
  'smithsonian_open_access_html',
  'home_depot_lowes_html',
  'electronics_retail_specs_html',
  'home_goods_jsonld_html',
  'auto_parts_fitment_html',
  'hardware_farm_specs_html',
  'brightspot_html',
  'wp_vip_newspack_html',
  'nyt_html',
  'npr_pbs_html',
  'medium_html',
  'newsletter_archives_html',
  'newswire_html',
  'podcasts_apple_html',
  'vimeo_html',
  'wistia_html',
  'brightcove_html',
  'jwplayer_html',
  'twitch_kick_html',
  'rumble_odysee_html',
  'usajobs_html',
  'midmarket_career_html',
  'hourly_smb_ats_html',
  'enterprise_ats_full_html',
  'tech_job_boards_jsonld_html',
  'state_workforce_boards_html',
  'deps_dev_html',
  'docs_rs_html',
  'readthedocs_sphinx_html',
  'javadoc_dokka_html',
  'cran_html',
  'cocoapods_html',
  'chocolatey_html',
  'snapcraft_html',
  'repology_html',
  'mcp_directory_html',
  'api_docs_portal_html',
  'kaggle_html',
  'replicate_html',
  'civitai_html',
  'edge_cloud_changelog_html',
  'ticketmaster_html',
  'county_assessor_html',
  'hud_fhfa_html',
  'mlb_statsapi_html',
  'nhl_api_html',
  'slideshare_html',
  'speakerdeck_html',
  'public_share_html',
  'typeform_html',
  'jotform_html',
  'civicplus_agenda_html',
  'courseleaf_courses_html',
  'chambermaster_html',
  'schema_recipe_html',
  'schema_event_html',
  'schema_localbusiness_html',
  'job_boards_jsonld_html',
  'laserfiche_missing_repo_html',
  'costco_sams_club_html',
  'target_html',
  'ncaa_espn_html',
  'pacer_case_locator_html',
  'state_court_portals_html',
  // Wave 3 B1 Category A (Local Gov #202-#216, deduplicated with #140)
  'govdelivery_html',
  'municipal_cms_html',
  'boarddocs_html',
  'civicclerk_html',
  'primegov_html',
  'agenda_portal_html',
  'accela_html',
  'tyler_energov_html',
  'opengov_html',
  'public_bid_html',
  'arcgis_hub_html',
  'junar_tyler_html',
  // Wave 3 B1 Category B (Education #217-#225, deduplicated with #140)
  'finalsite_html',
  'blackboard_wcm_html',
  'edlio_thrillshare_html',
  'acalog_html',
  'coursedog_html',
  'canvas_public_html',
  'edx_coursera_html',
  'schema_course_html',
  // Wave 3 B1 Category C (Public/Staffing Jobs #226-#233)
  'neogov_html',
  'bullhorn_portal_html',
  'taleo_full_html',
  'paradox_olivia_html',
  'staffing_ats_pack_html',
  'smb_ats_full_html',
  'edu_job_boards_html',
  'healthcare_careers_html',
  // Wave 3 B2 Category D (Universal Schema.org #237-#241, deduplicated with #140)
  'schema_vehicle_html',
  'schema_faq_howto_html',
  'schema_dataset_html',
  'schema_software_app_html',
  'schema_medical_html',
  // Wave 3 B2 Category E (Community #243-#250, deduplicated with #140)
  'wild_apricot_html',
  'association_ams_html',
  'bikereg_usacycling_html',
  'lemmy_html',
  'fediverse_pack_html',
  // Wave 3 B2 Categories F/G/H (Property, Restaurant & IR/Newsrooms #251-#261)
  'multifamily_portals_html',
  'idx_broker_showcase_html',
  'bentobox_html',
  'square_toast_menu_html',
  'schema_menu_html',
  'q4_ir_html',
  'ir_portal_pack_html',
  'company_newsrooms_html',
  // Wave 3 B2 Category I (Store Add-Ons #263-#270, deduplicated with #140)
  'shopify_hydrogen_html',
  'recharge_bold_subscriptions_html',
  'shopify_filter_apps_html',
  'rebuy_searchanise_html',
  'aftership_tracking_html',
  'branded_tracking_pack_html',
  'gorgias_reamaze_html',
  'klaviyo_attentive_forms_html',
  // Wave 3 B3 Category J (Trade, Tariffs & Sanctions #271-#278)
  'usitc_hts_html',
  'cbp_cross_html',
  'census_foreign_trade_html',
  'ustr_301_html',
  'trade_gov_csl_html',
  'ofac_html',
  'bis_entity_list_html',
  'import_alerts_fda_aphis_html',
  // Wave 3 B3 Category K1 (Regulators & Enforcement #279-#288)
  'dol_enforcement_html',
  'osha_establishment_html',
  'nlrb_cases_html',
  'eeoc_litigation_html',
  'ftc_cases_html',
  'fcc_ecfs_html',
  'fcc_uls_html',
  'ferc_nrc_dockets_html',
  'financial_regulators_html',
  'oversight_gov_html',
  // Wave 3 B3 Category K2 (Reports, Health, Price Transparency & Tracking #289-#300)
  'gao_reports_html',
  'cbo_html',
  'everycrs_html',
  'gov_wp_newsroom_html',
  'gsa_site_scanning_html',
  'va_facilities_html',
  'healthcare_gov_html',
  'cms_price_transparency_html',
  'medicaid_nadac_html',
  'usps_docs_html',
  'sba_dsbs_loans_html',
  // Wave 3 B4 Category L (Research & Scholarly #301-#314)
  'semantic_scholar_html',
  'unpaywall_html',
  'core_ac_html',
  'orcid_html',
  'ror_html',
  'dblp_html',
  'biorxiv_medrxiv_html',
  'nasa_ads_html',
  'nih_reporter_html',
  'nsf_awards_html',
  'doe_osti_html',
  'research_repo_pack_html',
  'datacite_html',
  // Wave 3 B4 Category M (Security & Vulnerability Intelligence #315-#326)
  'cisa_kev_html',
  'mitre_attack_html',
  'mitre_cwe_capec_html',
  'cve_org_html',
  'cisa_advisories_html',
  'exploit_db_html',
  'cert_transparency_html',
  'bgp_he_html',
  // Wave 3 B4 Category N (Developer Infrastructure #327-#340)
  'bitbucket_html',
  'sourceforge_launchpad_html',
  'bugzilla_html',
  'jira_public_html',
  'wordpress_plugin_html',
  'vscode_marketplace_html',
  'chrome_web_store_html',
  'artifact_hub_html',
  'puppet_forge_html',
  'apis_guru_html',
  'endoflife_html',
  'caniuse_html',
  'bundle_packagephobia_html',
  // Wave 3 B5 Category O1 (Bike Components & Help #341-#349)
  'fox_ridefox_html',
  'park_tool_html',
  'ifixit_html',
  'ebike_drive_systems_html',
  'specialized_turbo_support_html',
  'bicycle_tire_specs_html',
  'wheel_hub_specs_html',
  'bicycle_brake_docs_html',
  'suspension_cockpit_compat_html',
  // Wave 3 B5 Category O2 (Bike & E-Bike OEMs, Geometry & Compliance #350-#358)
  'qbp_frame_brands_html',
  'mtb_geometry_brands_html',
  'geometrygeeks_99spokes_html',
  'sheldon_brown_html',
  'ul_product_iq_html',
  'e_bike_state_laws_html',
  'cpsc_ebike_incidents_html',
  // Wave 3 B5 Category P (Resale & Marketplaces #359-#367)
  'used_bikes_shopify_html',
  // Wave 3 B6 Category Q (Product Identity & GTIN #368-#374 + fcc-id enrichment)
  'gs1_us_html',
  'open_icecat_html',
  'upcitemdb_barcodelookup_html',
  'open_product_wikidata_html',
  'energy_star_html',
  'fcc_test_report_html',
  'fcc_id_html',
  'prop65_warnings_html',
  // Wave 3 B6 Category R (Media, Entertainment & Lyrics #375-#386)
  'tmdb_html',
  'imdb_datasets_html',
  'musicbrainz_html',
  'discogs_html',
  'podcast_index_html',
  'spotify_html',
  'setlist_lastfm_html',
  'igdb_html',
  'bandcamp_html',
  'genius_lyrics_html',
  // Wave 3 B6 Category S (Finance & Market Data #387-#392)
  'fed_h15_html',
  'msrb_emma_html',
  'ffiec_cdr_html',
  // Wave 3 B6 Category T (Open Social & Creator #393-#400)
  'threads_html',
  'farcaster_html',
  'product_hunt_html',
  'patreon_public_html',
]);

const pslDatPath = join(manifestsDir, 'public_suffix_list.dat');
const pslExact = new Map();
const pslWildcards = new Map();
const pslExceptions = new Map();
{
  let inPrivate = false;
  for (const rawLine of readFileSync(pslDatPath, 'utf8').split(/\r?\n/)) {
    const line = rawLine.trim();
    if (!line) continue;
    if (line.startsWith('//')) {
      if (line.includes('===BEGIN PRIVATE DOMAINS===')) inPrivate = true;
      else if (line.includes('===END PRIVATE DOMAINS===')) inPrivate = false;
      continue;
    }
    if (line.startsWith('!')) pslExceptions.set(line.slice(1), inPrivate);
    else if (line.startsWith('*.')) pslWildcards.set(line.slice(2), inPrivate);
    else pslExact.set(line, inPrivate);
  }
}

function normalizeHostLabels(rawHost) {
  let clean = String(rawHost ?? '').trim().toLowerCase();
  if (!clean || clean.startsWith('.')) return null;
  clean = clean.replace(/\.+$/, '');
  if (!clean || /[\s/*\\:?#@[\]]/.test(clean)) return null;
  if (/[^\x20-\x7e]/.test(clean)) {
    try {
      clean = new URL(`http://${clean}`).hostname.toLowerCase();
    } catch {
      return null;
    }
  }
  const labels = clean.split('.');
  for (const l of labels) {
    if (!l || l.length > 63 || l.startsWith('-') || l.endsWith('-') || !/^[a-z0-9-]+$/.test(l)) {
      return null;
    }
  }
  const tld = labels[labels.length - 1];
  if (tld.charCodeAt(0) >= 48 && tld.charCodeAt(0) <= 57) return null;
  return labels;
}

function matchPsl(labels) {
  let suffixLen = 1;
  let isPrivate = false;
  for (let i = 0; i < labels.length; i++) {
    const cand = labels.slice(i).join('.');
    const rem = labels.length - i;
    if (pslExceptions.has(cand)) return { suffixLen: rem - 1, isPrivate: pslExceptions.get(cand) };
    if (pslExact.has(cand) && rem > suffixLen) {
      suffixLen = rem;
      isPrivate = pslExact.get(cand);
    }
    if (i > 0 && pslWildcards.has(cand) && rem + 1 > suffixLen) {
      suffixLen = rem + 1;
      isPrivate = pslWildcards.get(cand);
    }
  }
  return { suffixLen, isPrivate };
}

export function getRegistrableDomain(host) {
  const labels = normalizeHostLabels(host);
  if (!labels) return null;
  const { suffixLen } = matchPsl(labels);
  if (labels.length <= suffixLen) return null;
  return labels.slice(labels.length - suffixLen - 1).join('.');
}

export function isPublicOrPrivateSuffix(host) {
  return getRegistrableDomain(host) === null;
}

export function hasPrivateSharedHostingSuffix(host) {
  const labels = normalizeHostLabels(host);
  if (!labels) return false;
  const { isPrivate } = matchPsl(labels);
  return isPrivate || pslWildcards.get(labels.join('.')) === true;
}

function normalizeManifestDomainPattern(raw) {
  return String(raw ?? '').trim().toLowerCase().replace(/\.+$/, '');
}

function claimedRegistrableDomains(domains) {
  const regs = new Set();
  for (const raw of domains ?? []) {
    const d = normalizeManifestDomainPattern(raw);
    if (!d) continue;
    const probe = d.startsWith('*.') && !d.slice(2).includes('*') ? d.slice(2) : d.includes('*') ? '' : d;
    if (!probe) continue;
    const reg = getRegistrableDomain(probe);
    if (reg) regs.add(reg);
  }
  return regs;
}

/**
 * Frozen 5-entry built-in public-archive map for existing cross-domain public APIs.
 * No new or contributor manifest can point `twin.fetchUrl` to another registrable domain.
 */
const APPROVED_CROSS_DOMAIN_TWIN_HOSTS = Object.freeze(
  new Map([
    ['cpsc-recalls', Object.freeze(new Set(['www.saferproducts.gov']))],
    ['doi-crossref', Object.freeze(new Set(['api.crossref.org']))],
    ['ecfr', Object.freeze(new Set(['www.govinfo.gov']))],
    ['hackernews', Object.freeze(new Set(['hn.algolia.com', 'hacker-news.firebaseio.com']))],
    ['jazzhr', Object.freeze(new Set(['app.jazz.co']))],
    ['maven-central', Object.freeze(new Set(['search.maven.org']))],
    ['npm-registry', Object.freeze(new Set(['registry.npmjs.org', 'cdn.jsdelivr.net']))],
    ['osv-ghsa', Object.freeze(new Set(['api.osv.dev']))],
    ['pubmed-pmc', Object.freeze(new Set(['www.ebi.ac.uk']))],
  ]),
);

/**
 * Explicit allowlist of vetted multi-tenant platform wildcard patterns permitted in compiled manifests.
 * No new manifest may claim an arbitrary wildcard suffix without updating this security-reviewed allowlist.
 */
const APPROVED_WILDCARD_DOMAIN_PATTERNS = new Set([
  '*.arcgis.com',
  '*.bamboohr.com',
  '*.breezy.hr',
  '*.recruitee.com',
  '*.jobs.personio.de',
  '*.jobs.personio.com',
  '*.oraclecloud.com',
  'gitlab.*',
  '*.icims.com',
  '*.applytojob.com',
  '*.legistar.com',
  '*.wikipedia.org',
  '*.openfoodfacts.org',
  '*.pinpointhq.com',
  '*.reddit.com',
  'careers.*.com',
  'jobs.*.com',
  '*.myshopify.com',
  '*.mybigcommerce.com',
  '*.socrata.com',
  '*.stackexchange.com',
  '*.teamtailor.com',
  '*.zendesk.com',
  '*.giant-bicycles.com',
  '*.liv-cycling.com',
  // Wave 3 B1 Category A
  '*.civicclerk.com',
  '*.primegov.com',
  '*.escribemeetings.com',
  '*.novusagenda.com',
  '*.civicweb.net',
  '*.opengov.com',
  '*.bonfirehub.com',
  '*.hub.arcgis.com',
  '*.opendata.arcgis.com',
  '*.opendatasoft.com',
  '*.junar.com',
  // Wave 3 B1 Category B
  '*.edlio.com',
  '*.apptegy.us',
  '*.sites.thrillshare.com',
  '*.acalog.com',
  '*.coursedog.com',
  '*.instructure.com',
  // Wave 3 B1 Category C
  '*.governmentjobs.com',
  '*.schooljobs.com',
  '*.bullhornstaffing.com',
  '*.taleo.net',
  '*.paradox.ai',
  '*.jobdiva.com',
  '*.ceipal.com',
  '*.zohorecruit.com',
  '*.freshteam.com',
  '*.homerun.co',
  '*.healthcaresource.com',
  // Wave 3 B2 Category E
  '*.chambermaster.com',
  '*.growthzoneapp.com',
  '*.wildapricot.org',
  '*.memberclicks.net',
  '*.site-ym.com',
  // Wave 3 B2 Categories F/G/H
  '*.appfolio.com',
  '*.managebuilding.com',
  '*.propertyware.com',
  '*.rentmanager.com',
  '*.rentcafe.com',
  '*.entrata.com',
  '*.realpage.com',
  '*.idxbroker.com',
  '*.popmenu.com',
  '*.getbento.com',
  '*.q4web.com',
  '*.prowly.com',
  '*.prezly.com',
  // Wave 3 B2 Category I
  '*.aftership.com',
  '*.narvar.com',
  '*.gorgias.help',
  '*.reamaze.com',
  // Wave 3 B5 Category P
  '*.craigslist.org',
  '*.gumroad.com',
  '*.lemonsqueezy.com',
  // Wave 3 B6 Category R
  '*.bandcamp.com',
]);

const RESERVED_CORE_ATS_DOMAINS = new Set([
  'jobs.ashbyhq.com',
  '*.myworkdayjobs.com',
  '*.myworkdaysite.com',
]);

/**
 * Simple, auditable wildcard matcher for the 3 allowlisted shapes (`*.suffix`, `gitlab.*`, `careers.*.com` / `jobs.*.com`).
 */
export function matchesApprovedWildcard(rawWildcard, rawCandidate) {
  const w = normalizeManifestDomainPattern(rawWildcard);
  const c = normalizeManifestDomainPattern(rawCandidate);
  if (!w || !c || !w.includes('*')) return false;
  if (w === c) return true;
  if (w.startsWith('*.') && !w.slice(2).includes('*')) {
    const suf = w.slice(2);
    return c !== suf && c.endsWith(`.${suf}`);
  }
  if (w.endsWith('.*') && !w.slice(0, -2).includes('*')) {
    const pre = w.slice(0, -2);
    return c.startsWith(`${pre}.`) && c.length > pre.length + 1;
  }
  const star = w.indexOf('*');
  if (star > 0 && w.lastIndexOf('*') === star) {
    const head = w.slice(0, star);
    const tail = w.slice(star + 1);
    return c.startsWith(head) && c.endsWith(tail) && c.length > head.length + tail.length;
  }
  return false;
}

const APPROVED_SAP_ATS_EXACT_EXEMPTIONS = Object.freeze(
  new Set([
    'enterprise-ats:jobs.smartrecruiters.com',
    'enterprise-ats:jobs.jobvite.com',
    'gem-ats:jobs.gem.com',
    'ukg-paylocity-dover:jobs.dover.com',
    'paradox-olivia:jobs.mchire.com',
    'staffing-ats-pack:jobs.crelate.com',
    'smb-ats-full:jobs.manatal.com',
    'edu-job-boards:jobs.chronicle.com',
  ]),
);

function isExemptSapAtsExactClaim(wildOwnerId, wildPat, exactOwnerId, exactDom) {
  return wildOwnerId === 'sap-rmk-jibe' && wildPat === 'jobs.*.com' && APPROVED_SAP_ATS_EXACT_EXEMPTIONS.has(`${exactOwnerId}:${exactDom}`);
}

const APPROVED_PATH_DISJOINT_EXACT_EXEMPTIONS = Object.freeze(
  new Set([
    'cpsc-ebike-incidents|cpsc-recalls:saferproducts.gov',
    'cpsc-ebike-incidents|cpsc-recalls:www.saferproducts.gov',
  ]),
);

function isExemptPathDisjointExactClaim(ownerA, ownerB, exactDom) {
  const pair = [ownerA, ownerB].sort().join('|');
  return APPROVED_PATH_DISJOINT_EXACT_EXEMPTIONS.has(`${pair}:${exactDom}`);
}

// Shared route spec (PRIMITIVES-RFC P35). The messages are Go's SharedRouteDSLV2Err* constants
// (internal/extract/shared_route_spec.go); internal/extract/testdata/shared_route_spec_validation_cases.json pins both.
export const SHARED_ROUTE_DSLV2_ERRORS = Object.freeze({
  needsDsl2: 'top-level dslV2 shared by routes requires dsl: 2',
  unused:
    'top-level dslV2 is not inherited by any route (a route inherits it when it sets none of extract, dslV2 or uses)',
});

/** Reports whether a manifest's top-level dslV2 is the shared spec of its routes[] / htmlRoutes[] (Go: manifestSharesRouteDSLV2). */
export function manifestSharesRouteDslV2(m) {
  return Boolean(
    m &&
      m.dslV2 !== undefined &&
      ((Array.isArray(m.routes) && m.routes.length > 0) || (Array.isArray(m.htmlRoutes) && m.htmlRoutes.length > 0)) &&
      !m.match &&
      !m.twin &&
      m.extract === undefined &&
      m.uses === undefined &&
      m.params === undefined &&
      m.justification === undefined,
  );
}

/** Reports whether a route sets none of extract, dslV2 or uses, so it inherits the shared spec (Go: routeInheritsSharedDSLV2). */
export function routeInheritsSharedDslV2(r) {
  return Boolean(r) && r.extract === undefined && r.dslV2 === undefined && r.uses === undefined;
}

/** Reports whether an htmlRoute is `mode: "dsl_v2"` with no inline dslV2 or uses, so it inherits the shared spec (Go: htmlRouteInheritsSharedDSLV2). */
export function htmlRouteInheritsSharedDslV2(hr) {
  return Boolean(hr) && hr.mode === 'dsl_v2' && hr.dslV2 === undefined && hr.uses === undefined;
}

const SCHEMA_KEYS = {
  manifest: new Set([
    'id', 'name', 'category', 'description', 'domains', 'universalEngine', 'hashRoutes', 'completeOutput', 'exampleUrls',
    'auth_mode', 'requires_page_key_opt_in', 'user_agent_profile', 'min_interval_ms', 'max_cache_ttl_ms', 'max_concurrent', 'strict_robots', 'detect_only',
    'dsl', 'dslV2', 'uses', 'params', 'justification',
    'match', 'twin', 'extract', 'routes', 'htmlRoutes', 'catalog',
  ]),
  route: new Set(['match', 'twin', 'extract', 'dslV2', 'uses', 'params', 'justification']),
  match: new Set([
    'anyOf', 'hosts', 'excludeHosts', 'socrataHost', 'hostSubdomain', 'hostMap',
    'optionalLeadingLocale', 'exactSegments', 'minSegments', 'maxSegments',
    'pathPrefix', 'pathSuffix', 'pathEquals', 'pathContainsSegment',
    'excludeSegmentSuffixes', 'allSegmentsCharset', 'reservedFirstSegment',
    'scanSegment', 'splitOnSegment', 'arcgisRestLayer',
    'pathSegments', 'queryParams', 'derivedParams', 'defaults',
  ]),
  paramSegment: new Set([
    'param', 'charset', 'allowValues', 'reserved', 'stripPrefix', 'stripSuffix',
    'minLen', 'maxLen', 'greedy', 'optional', 'transform',
  ]),
  queryParam: new Set([
    'name', 'names', 'param', 'charset', 'allowValues', 'minLen', 'maxLen', 'optional', 'default', 'transform',
  ]),
  hostSubdomain: new Set(['suffix', 'param', 'reserved', 'stripOptional2LetterRegion']),
  hostMap: new Set(['param', 'exact', 'stripWww', 'suffixSubdomain']),
  scanSegment: new Set([
    'afterLiteral', 'lastOrBeforeLiteral', 'scanLast', 'param', 'charset',
    'stripPrefix', 'requirePrefix', 'stripSuffix', 'minLen', 'maxLen', 'transform',
  ]),
  splitOnSegment: new Set(['delimiter', 'leftParam', 'leftMinSegs', 'afterLiteral', 'rightParam', 'tailParam']),
  derivedParam: new Set(['fromParam', 'transform']),
  twin: new Set([
    'id', 'fetchUrl', 'rawPathParams', 'overridePathIf', 'setQueryParams', 'defaultQueryParams', 'forwardQueryParams',
    'kind', 'accept',
    'method', 'requestBody', 'contentType', 'headers', 'maxBytes', 'fallbackFetchUrl', 'notFoundText', 'companion',
    'requires_page_key_opt_in', 'auth_mode',
  ]),
  detectOnly: new Set([
    'official_api', 'recommended_mcp', 'handoff_adapter', 'allow_json_ld_fallback', 'reason', 'guidance',
  ]),
  overridePathIf: new Set(['matchPaths', 'newPath']),
  forwardQueryParam: new Set(['name', 'charset', 'allowValues', 'minLen', 'maxLen', 'transform']),
  extract: new Set([
    'commerceMode', 'jsonMode', 'icimsPortal', 'textMode', 'pathParam', 'xml', 'jsonSource',
    'wrapRootArrayAs', 'unwrapFirstArrayElement', 'rootPath', 'rejectIfFieldTruthy',
    'requireFieldEquals', 'requireArrayItemField', 'findInArray', 'fallbackExtract',
    'requireFields', 'requireAnyFields', 'requireVars', 'vars', 'codeByPath',
    'titleTemplate', 'titleWhenVar', 'titleFallbackTemplate',
    'descriptionVar', 'descriptionTemplate', 'authorVar', 'authorTemplate', 'publishedTimeVar',
    'blockquoteTemplate', 'blockquoteWhenVar', 'metaLine', 'metaLineItalic',
    'footerItalicTemplate', 'footerItalicWhenVar', 'introVar', 'bullets',
    'objectLinksPath', 'bodyVar', 'sections', 'linksVars', 'linkTemplates', 'recordFields',
  ]),
  varSpec: new Set([
    'paths', 'dynamicKeyPath', 'nestedSubValues', 'tocHeading', 'findInArrayLang', 'preferWhere',
    'template', 'whenVars', 'whenAnyVars', 'fallbackVar', 'firstNonMatchingKey',
    'subField', 'subFieldsJoin', 'itemWrap', 'join', 'limit', 'format',
    'trueValue', 'falseValue', 'stripFrontmatter', 'stripPrefix', 'stripSuffix',
    'replaceAll', 'excludeEquals', 'equalsVar', 'trim', 'upper', 'lower',
    'requireHttps', 'requireHttpPrefix', 'sliceMax', 'default', 'fallbackTemplate',
  ]),
  bullet: new Set(['label', 'template', 'whenVar', 'unlessVar']),
  section: new Set([
    'heading', 'headingTemplate', 'whenVar', 'unlessVar', 'textVar',
    'arrayPath', 'parallelArrays', 'minItems', 'emptyText', 'filter', 'dedupeBy', 'sortBy',
    'columns', 'listArrayPath', 'subsectionsArrayPath', 'subsectionHeadingTemplate',
    'subsectionAltHeadingTemplate', 'subsectionAltWhenVar', 'subsectionBodyVar', 'subsectionSubkeys',
    'treeComments', 'limit', 'indentField', 'indentOffset', 'maxIndent',
    'itemTemplate', 'requireItemVar', 'itemVars', 'collectLinkVars', 'linkScanLimit',
    'recordFields', 'paginationMeta',
  ]),
  column: new Set([
    'header', 'paths', 'template', 'fallbackVar', 'format',
    'outcomesField', 'pricesField', 'defaultOutcomes', 'stripPrefix', 'code', 'sliceMax',
  ]),
  xml: new Set([
    'mode', 'requireAnyTags', 'itemTag', 'channelTitleFallbackParam', 'firstItemVars',
    'titleTemplate', 'emptyText', 'limit', 'requireItemVar', 'itemVars',
    'columns', 'collectLinkVar', 'recordFields', 'emitTotals',
  ]),
  xmlItemVar: new Set(['tags', 'splitColonPart', 'sliceMax', 'default']),
  htmlRoute: new Set([
    'id', 'match', 'mode', 'uses', 'params', 'justification', 'dslV2',
    'jsonLdTypes', 'embeddedBalancedKey', 'vars',
    'requireVars', 'requireBulletsOrVars', 'titleTemplate', 'titleWhenVar', 'titleFallbackTemplate',
    'descriptionVar', 'authorVar', 'publishedTimeVar', 'blockquoteTemplate', 'blockquoteWhenVar',
    'metaItalicTemplate', 'metaItalicWhenVar', 'introVar', 'bullets', 'bodyVar', 'bodyFallbackHeading',
    'sections', 'appendCurrentMdDelta', 'linkTemplates', 'preserveBodyLinksFromVar',
    'scriptId', 'dataAttr', 'extract', 'xml', 'cleanPreset',
  ]),
  htmlVar: new Set([
    'jsonLdPaths', 'embeddedPaths', 'metaKeys', 'allMetaKey', 'cssText', 'cssAttr',
    'cssAllText', 'cssHtmlToMd', 'regexExtract', 'template', 'whenVars', 'whenAnyVars',
    'fallbackVar', 'fallbackTemplate', 'default', 'join', 'limit', 'format', 'currencyVar',
    'stripPrefix', 'stripSuffix', 'stripRegexSuffix', 'replaceAll', 'sliceMax', 'minLen', 'trim',
  ]),
  catalog: new Set([
    'platform', 'pauseMs', 'pageCap', 'firstPageTemplate', 'collectionPageTemplate',
    'perPage', 'maxVariantsPerProduct', 'maxImagesPerProduct',
  ]),
};

function isAsciiPrintable(s) {
  if (typeof s !== 'string' || s.length === 0) return false;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x20 || c > 0x7e) return false;
  }
  return true;
}

export function checkAstSafety(node, ctxPath) {
  if (!node || typeof node !== 'object') return;
  if (isAlias(node)) {
    throw new Error(`${ctxPath}: YAML alias (*alias) is forbidden`);
  }
  if (node.anchor) {
    throw new Error(`${ctxPath}: YAML anchor (&${node.anchor}) is forbidden`);
  }
  if (node.tag) {
    throw new Error(`${ctxPath}: explicit YAML tag (${node.tag}) is forbidden`);
  }
  if (isMap(node)) {
    for (const pair of node.items) {
      if (!isPair(pair)) continue;
      checkAstSafety(pair.key, ctxPath);
      if (isScalar(pair.key)) {
        const k = String(pair.key.value ?? '');
        if (k === '<<') throw new Error(`${ctxPath}: YAML merge key (<<) is forbidden`);
        if (!isAsciiPrintable(k)) throw new Error(`${ctxPath}: non-ASCII YAML key "${k}" is forbidden`);
      }
      const keyLabel = isScalar(pair.key) ? String(pair.key.value ?? '') : '?';
      checkAstSafety(pair.value, `${ctxPath}.${keyLabel}`);
    }
  } else if (isSeq(node)) {
    node.items.forEach((child, i) => checkAstSafety(child, `${ctxPath}[${i}]`));
  }
}

let activeValidationMeta = null;

function assertAllowedKeys(obj, allowSet, ctxPath) {
  if (!obj || typeof obj !== 'object' || Array.isArray(obj)) {
    const loc = activeValidationMeta
      ? formatLocPrefix(activeValidationMeta.fileLabel, ctxPath, activeValidationMeta.locIndex)
      : ctxPath;
    throw new Error(`${loc}: expected object mapping`);
  }
  for (const k of Object.keys(obj)) {
    if (!isAsciiPrintable(k)) {
      const loc = activeValidationMeta
        ? formatLocPrefix(activeValidationMeta.fileLabel, ctxPath, activeValidationMeta.locIndex, k)
        : ctxPath;
      throw new Error(`${loc}: non-ASCII key "${k}" is forbidden`);
    }
    if (!allowSet.has(k)) {
      const loc = activeValidationMeta
        ? formatLocPrefix(activeValidationMeta.fileLabel, ctxPath, activeValidationMeta.locIndex, k)
        : ctxPath;
      const scope = activeValidationMeta ? scopeDisplayName(activeValidationMeta.fileLabel, ctxPath) : ctxPath;
      const hint = formatDidYouMean(k, allowSet);
      throw new Error(`${loc}: unknown or case-mismatched schema key "${k}" in ${scope}${hint}`);
    }
  }
}

const VALID_CHARSET_SET = new Set(VALID_CHARSETS);
const VALID_PARAM_TRANSFORM_SET = new Set(VALID_PARAM_TRANSFORMS);
const VALID_V1_FORMAT_SET = new Set(VALID_V1_FORMATS);

function assertOptionalEnum(val, allowSet, ctxPath, fieldName) {
  if (val === undefined) return;
  if (typeof val !== 'string' || !allowSet.has(val)) {
    throw new Error(`${ctxPath}.${fieldName}: invalid value "${String(val)}"${formatDidYouMean(val, allowSet)}`);
  }
}

function validateMatch(match, ctxPath) {
  assertAllowedKeys(match, SCHEMA_KEYS.match, ctxPath);
  assertOptionalEnum(match.allSegmentsCharset, VALID_CHARSET_SET, ctxPath, 'allSegmentsCharset');
  for (const [i, sub] of (match.anyOf ?? []).entries()) {
    validateMatch(sub, `${ctxPath}.anyOf[${i}]`);
  }
  if (match.hostSubdomain) {
    assertAllowedKeys(match.hostSubdomain, SCHEMA_KEYS.hostSubdomain, `${ctxPath}.hostSubdomain`);
  }
  if (match.hostMap) {
    assertAllowedKeys(match.hostMap, SCHEMA_KEYS.hostMap, `${ctxPath}.hostMap`);
  }
  if (match.scanSegment) {
    assertAllowedKeys(match.scanSegment, SCHEMA_KEYS.scanSegment, `${ctxPath}.scanSegment`);
    if (match.scanSegment.scanLast !== undefined && typeof match.scanSegment.scanLast !== 'boolean') {
      throw new Error(`${ctxPath}.scanSegment.scanLast: must be boolean`);
    }
    assertOptionalEnum(match.scanSegment.charset, VALID_CHARSET_SET, `${ctxPath}.scanSegment`, 'charset');
    assertOptionalEnum(match.scanSegment.transform, VALID_PARAM_TRANSFORM_SET, `${ctxPath}.scanSegment`, 'transform');
  }
  if (match.splitOnSegment) {
    assertAllowedKeys(match.splitOnSegment, SCHEMA_KEYS.splitOnSegment, `${ctxPath}.splitOnSegment`);
  }
  for (const [i, seg] of (match.pathSegments ?? []).entries()) {
    if (typeof seg === 'string') continue;
    assertAllowedKeys(seg, SCHEMA_KEYS.paramSegment, `${ctxPath}.pathSegments[${i}]`);
    if (typeof seg.param !== 'string' || !seg.param) {
      throw new Error(`${ctxPath}.pathSegments[${i}]: missing param name`);
    }
    assertOptionalEnum(seg.charset, VALID_CHARSET_SET, `${ctxPath}.pathSegments[${i}]`, 'charset');
    assertOptionalEnum(seg.transform, VALID_PARAM_TRANSFORM_SET, `${ctxPath}.pathSegments[${i}]`, 'transform');
    for (const listKey of ['reserved', 'allowValues']) {
      if (seg[listKey] !== undefined) {
        if (!Array.isArray(seg[listKey]) || !seg[listKey].every((x) => typeof x === 'string')) {
          throw new Error(`${ctxPath}.pathSegments[${i}].${listKey}: must be array of strings`);
        }
      }
    }
  }
  for (const [i, qp] of (match.queryParams ?? []).entries()) {
    assertAllowedKeys(qp, SCHEMA_KEYS.queryParam, `${ctxPath}.queryParams[${i}]`);
    assertOptionalEnum(qp.charset, VALID_CHARSET_SET, `${ctxPath}.queryParams[${i}]`, 'charset');
    assertOptionalEnum(qp.transform, VALID_PARAM_TRANSFORM_SET, `${ctxPath}.queryParams[${i}]`, 'transform');
  }
  if (match.derivedParams) {
    for (const [dk, dv] of Object.entries(match.derivedParams)) {
      assertAllowedKeys(dv, SCHEMA_KEYS.derivedParam, `${ctxPath}.derivedParams.${dk}`);
      assertOptionalEnum(dv.transform, VALID_PARAM_TRANSFORM_SET, `${ctxPath}.derivedParams.${dk}`, 'transform');
    }
  }
}

function validateExtract(ext, ctxPath) {
  assertAllowedKeys(ext, SCHEMA_KEYS.extract, ctxPath);
  assertOptionalEnum(ext.commerceMode, VALID_COMMERCE_MODES, ctxPath, 'commerceMode');
  assertOptionalEnum(ext.jsonMode, VALID_JSON_MODES, ctxPath, 'jsonMode');
  assertOptionalEnum(ext.textMode, VALID_TEXT_MODES, ctxPath, 'textMode');
  if (ext.fallbackExtract) {
    validateExtract(ext.fallbackExtract, `${ctxPath}.fallbackExtract`);
  }
  if (ext.vars) {
    for (const [vk, vs] of Object.entries(ext.vars)) {
      assertAllowedKeys(vs, SCHEMA_KEYS.varSpec, `${ctxPath}.vars.${vk}`);
      assertOptionalEnum(vs.format, VALID_V1_FORMAT_SET, `${ctxPath}.vars.${vk}`, 'format');
    }
  }
  for (const [i, ml] of (ext.metaLine ?? []).entries()) {
    assertAllowedKeys(ml, SCHEMA_KEYS.bullet, `${ctxPath}.metaLine[${i}]`);
    if (typeof ml.label === 'string' && /[{}]/.test(ml.label)) {
      throw new Error(`${ctxPath}.metaLine[${i}].label: template variables ({...}) are forbidden in labels`);
    }
  }
  for (const [i, b] of (ext.bullets ?? []).entries()) {
    assertAllowedKeys(b, SCHEMA_KEYS.bullet, `${ctxPath}.bullets[${i}]`);
    if (typeof b.label === 'string' && /[{}]/.test(b.label)) {
      throw new Error(`${ctxPath}.bullets[${i}].label: template variables ({...}) are forbidden in labels`);
    }
  }
  for (const [i, sec] of (ext.sections ?? []).entries()) {
    assertAllowedKeys(sec, SCHEMA_KEYS.section, `${ctxPath}.sections[${i}]`);
    for (const [ci, col] of (sec.columns ?? []).entries()) {
      assertAllowedKeys(col, SCHEMA_KEYS.column, `${ctxPath}.sections[${i}].columns[${ci}]`);
    }
    if (sec.itemVars) {
      for (const [ivk, ivs] of Object.entries(sec.itemVars)) {
        assertAllowedKeys(ivs, SCHEMA_KEYS.varSpec, `${ctxPath}.sections[${i}].itemVars.${ivk}`);
        assertOptionalEnum(ivs.format, VALID_V1_FORMAT_SET, `${ctxPath}.sections[${i}].itemVars.${ivk}`, 'format');
      }
    }
  }
  if (ext.xml) {
    assertAllowedKeys(ext.xml, SCHEMA_KEYS.xml, `${ctxPath}.xml`);
    if (ext.xml.itemVars) {
      for (const [xk, xv] of Object.entries(ext.xml.itemVars)) {
        assertAllowedKeys(xv, SCHEMA_KEYS.xmlItemVar, `${ctxPath}.xml.itemVars.${xk}`);
      }
    }
  }
}

function hasRawDotOrBackslashPathSegments(rawUrl) {
  if (typeof rawUrl !== 'string' || rawUrl.includes('\\')) return true;
  if (/%5c/i.test(rawUrl)) return true;
  if (!rawUrl.startsWith('https://')) return true;
  const afterScheme = rawUrl.slice('https://'.length);
  const qOrHash = afterScheme.search(/[?#]/);
  const authAndPath = qOrHash >= 0 ? afterScheme.slice(0, qOrHash) : afterScheme;
  const firstSlash = authAndPath.indexOf('/');
  if (firstSlash < 0) return false;
  const rawPath = authAndPath.slice(firstSlash);
  for (const seg of rawPath.split('/')) {
    if (seg === '.' || seg === '..') return true;
    const dotDecoded = seg.replace(/%2e/gi, '.');
    if (dotDecoded === '.' || dotDecoded === '..') return true;
  }
  return false;
}

function isSafePublicHost(fetchUrl) {
  if (!fetchUrl.startsWith('https://') || /[\s\\]/.test(fetchUrl)) return false;
  if (hasRawDotOrBackslashPathSegments(fetchUrl)) return false;
  try {
    const u = new URL(fetchUrl);
    if (u.protocol !== 'https:' || u.username || u.password || u.hash) return false;
    if (u.port && u.port !== '443') return false;
    const h = u.hostname.toLowerCase().replace(/\.+$/, '');
    if (
      !h || h === 'localhost' || h.endsWith('.localhost') || h.endsWith('.local') ||
      h.endsWith('.internal') || h.endsWith('.nip.io') || h.endsWith('.sslip.io') ||
      h.endsWith('.xip.io') || !h.includes('.') || h.includes(':') ||
      isPublicOrPrivateSuffix(h) || hasPrivateSharedHostingSuffix(h)
    ) {
      return false;
    }
    const labels = h.split('.');
    if (labels.some((l) => !l)) return false;
    const tld = labels[labels.length - 1];
    if (tld.charCodeAt(0) >= 48 && tld.charCodeAt(0) <= 57) return false;
    return true;
  } catch {
    return false;
  }
}

function validateTwin(manifest, twin, ctxPath) {
  assertAllowedKeys(twin, SCHEMA_KEYS.twin, ctxPath);
  if (twin.kind !== 'json' && twin.kind !== 'text') {
    const loc = activeValidationMeta ? formatLocPrefix(activeValidationMeta.fileLabel, ctxPath, activeValidationMeta.locIndex, 'kind', true) : `${ctxPath}.kind`;
    throw new Error(`${loc}: twin.kind must be "json" or "text" (got "${String(twin.kind)}")${formatDidYouMean(twin.kind, ['json', 'text'])}`);
  }
  if (twin.id !== undefined && !VALID_ID_RE.test(twin.id)) {
    throw new Error(`${ctxPath}.id: invalid twin id "${twin.id}"`);
  }
  if (twin.requires_page_key_opt_in !== undefined && typeof twin.requires_page_key_opt_in !== 'boolean') {
    throw new Error(`${ctxPath}.requires_page_key_opt_in: must be boolean`);
  }
  if (twin.auth_mode !== undefined && (typeof twin.auth_mode !== 'string' || !VALID_AUTH_MODES.has(twin.auth_mode))) {
    const loc = activeValidationMeta ? formatLocPrefix(activeValidationMeta.fileLabel, ctxPath, activeValidationMeta.locIndex, 'auth_mode', true) : `${ctxPath}.auth_mode`;
    throw new Error(`${loc}: twin.auth_mode must be one of [${[...VALID_AUTH_MODES].join(', ')}] (got "${String(twin.auth_mode)}")${formatDidYouMean(twin.auth_mode, VALID_AUTH_MODES)}`);
  }
  if (twin.method !== undefined && twin.method !== 'GET' && twin.method !== 'POST') {
    const loc = activeValidationMeta ? formatLocPrefix(activeValidationMeta.fileLabel, ctxPath, activeValidationMeta.locIndex, 'method', true) : `${ctxPath}.method`;
    throw new Error(`${loc}: twin.method must be "GET" or "POST" (got "${String(twin.method)}")${formatDidYouMean(twin.method, ['GET', 'POST'])}`);
  }
  if (twin.requestBody !== undefined && (typeof twin.requestBody !== 'string' || twin.requestBody.length > 16_384)) {
    throw new Error(`${ctxPath}.requestBody: must be a string <= 16384 chars`);
  }
  if (twin.contentType !== undefined && (!isAsciiPrintable(twin.contentType) || twin.contentType.length > 128)) {
    throw new Error(`${ctxPath}.contentType: must be printable ASCII <= 128 chars`);
  }
  if (twin.headers !== undefined) {
    if (!twin.headers || typeof twin.headers !== 'object' || Array.isArray(twin.headers)) {
      throw new Error(`${ctxPath}.headers: must be string map`);
    }
    const entries = Object.entries(twin.headers);
    if (entries.length > 8) throw new Error(`${ctxPath}.headers: exceeds 8 entries`);
    let totalBytes = 0;
    for (const [hk, hv] of entries) {
      if (!/^[A-Za-z0-9!#$%&'*+.^_`|~-]{1,64}$/.test(hk)) {
        throw new Error(`${ctxPath}.headers: invalid header name "${hk}"`);
      }
      const lk = hk.toLowerCase();
      if (
        ['host', 'user-agent', 'authorization', 'cookie', 'cookie2', 'set-cookie', 'connection', 'keep-alive',
          'proxy-authenticate', 'proxy-authorization', 'proxy-connection', 'te', 'trailer', 'transfer-encoding',
          'upgrade', 'content-length', 'via', 'forwarded', 'signature', 'signature-input', 'signature-agent'].includes(lk) ||
        lk.startsWith('proxy-') || lk.startsWith('sec-') || lk.startsWith('cf-') || lk.startsWith('x-forwarded-') || lk.startsWith('x-real-ip')
      ) {
        throw new Error(`${ctxPath}.headers: forbidden header "${hk}"`);
      }
      if (typeof hv !== 'string' || !isAsciiPrintable(hv)) {
        throw new Error(`${ctxPath}.headers["${hk}"]: must be printable ASCII string`);
      }
      totalBytes += hk.length + hv.length;
      if (totalBytes > 2048) throw new Error(`${ctxPath}.headers: exceeds 2048 bytes`);
    }
  }
  if (
    twin.maxBytes !== undefined &&
    (!Number.isInteger(twin.maxBytes) || twin.maxBytes < 16_384 || twin.maxBytes > 4 * 1024 * 1024)
  ) {
    throw new Error(`${ctxPath}.maxBytes: must be an integer between 16384 and 4194304`);
  }
  if (twin.overridePathIf) {
    assertAllowedKeys(twin.overridePathIf, SCHEMA_KEYS.overridePathIf, `${ctxPath}.overridePathIf`);
  }
  if (twin.forwardQueryParams !== undefined) {
    if (!Array.isArray(twin.forwardQueryParams)) throw new Error(`${ctxPath}.forwardQueryParams: must be an array`);
    for (const [i, fq] of twin.forwardQueryParams.entries()) {
      const at = `${ctxPath}.forwardQueryParams[${i}]`;
      assertAllowedKeys(fq, SCHEMA_KEYS.forwardQueryParam, at);
      if (typeof fq.name !== 'string' || !/^[A-Za-z0-9_-]{1,64}$/.test(fq.name)) throw new Error(`${at}.name: required query parameter name`);
      assertOptionalEnum(fq.charset, VALID_CHARSET_SET, at, 'charset');
      assertOptionalEnum(fq.transform, VALID_PARAM_TRANSFORM_SET, at, 'transform');
    }
  }
  const fu = twin.fetchUrl;
  if (typeof fu !== 'string' || !fu.trim()) {
    throw new Error(`${ctxPath}.fetchUrl: required`);
  }
  if (twin.fallbackFetchUrl !== undefined) {
    // Fetched when the primary twin yields nothing (e.g. over maxBytes). It must be an absolute HTTPS template on the
    // same host as fetchUrl, so a fallback can never reach a domain the primary twin was not vetted for.
    const fb = twin.fallbackFetchUrl;
    if (
      typeof fb !== 'string' ||
      !fb.startsWith('https://') ||
      fb.includes('\\') ||
      /%5c/i.test(fb) ||
      fb.includes('{host}') ||
      fb.includes('{origin}') ||
      fu === '{requestUrl}'
    ) {
      throw new Error(`${ctxPath}.fallbackFetchUrl: must be an absolute https:// URL template beside an absolute fetchUrl`);
    }
    const sampleOf = (t) => t.replace(/\{[A-Za-z0-9_]+\}/g, 'sample');
    if (
      !isSafePublicHost(sampleOf(fb)) ||
      !fu.startsWith('https://') ||
      new URL(sampleOf(fb)).hostname.toLowerCase() !== new URL(sampleOf(fu)).hostname.toLowerCase()
    ) {
      throw new Error(`${ctxPath}.fallbackFetchUrl: must stay on the same host as fetchUrl ("${fb}")`);
    }
  }
  if (twin.notFoundText !== undefined) {
    const t = twin.notFoundText;
    if (typeof t !== 'string' || !t.trim() || Buffer.byteLength(t) > 128) {
      throw new Error(`${ctxPath}.notFoundText: must be a text of 1..128 bytes`);
    }
  }
  if (twin.companion !== undefined) {
    // A text document spliced into a twin body that lacks intoField (mirrors Go validateDeclarativeManifest). Its host passes
    // the same H7 cross-domain allowlist as fetchUrl below.
    const c = twin.companion;
    if (!c || typeof c !== 'object' || Array.isArray(c)) throw new Error(`${ctxPath}.companion: must be an object`);
    assertAllowedKeys(c, new Set(['fetchUrl', 'intoField', 'accept', 'maxBytes']), `${ctxPath}.companion`);
    if (twin.kind !== 'json') throw new Error(`${ctxPath}.companion: requires a json twin`);
    const cu = c.fetchUrl;
    if (
      typeof cu !== 'string' || !cu.startsWith('https://') || cu.includes('\\') || /%5c/i.test(cu) ||
      cu.includes('{host}') || cu.includes('{origin}') || !isSafePublicHost(cu.replace(/\{[A-Za-z0-9_]+\}/g, 'sample'))
    ) {
      throw new Error(`${ctxPath}.companion.fetchUrl: must be an absolute https:// URL template`);
    }
    if (typeof c.intoField !== 'string' || !/^[A-Za-z0-9_-]{1,64}$/.test(c.intoField)) {
      throw new Error(`${ctxPath}.companion.intoField: must be a simple field name`);
    }
    if (c.accept !== undefined && (typeof c.accept !== 'string' || !isAsciiPrintable(c.accept) || c.accept.length > 128)) {
      throw new Error(`${ctxPath}.companion.accept: must be printable ASCII <= 128 chars`);
    }
    if (c.maxBytes !== undefined && (!Number.isInteger(c.maxBytes) || c.maxBytes < 4096 || c.maxBytes > 1 << 20)) {
      throw new Error(`${ctxPath}.companion.maxBytes: must be an integer between 4096 and 1048576`);
    }
    const cHost = new URL(cu.replace(/\{[A-Za-z0-9_]+\}/g, 'sample')).hostname.toLowerCase().replace(/\.+$/, '');
    const cReg = getRegistrableDomain(cHost);
    const cApproved = APPROVED_CROSS_DOMAIN_TWIN_HOSTS.get(manifest.id);
    if ((!cReg || !claimedRegistrableDomains(manifest.domains).has(cReg)) && !(cApproved && cApproved.has(cHost))) {
      throw new Error(
        `${ctxPath}.companion.fetchUrl: cross-domain host "${cHost}" is not in APPROVED_CROSS_DOMAIN_TWIN_HOSTS (H7)`,
      );
    }
  }
  if (fu !== '{requestUrl}') {
    if (fu.includes('\\') || /%5c/i.test(fu)) {
      throw new Error(`${ctxPath}.fetchUrl: backslash is forbidden in "${fu}" (M11)`);
    }
    if (!fu.startsWith('https://') && !fu.startsWith('{origin}/')) {
      throw new Error(`${ctxPath}.fetchUrl: must start with https:// (got "${fu}")`);
    }
    if (fu.includes('{host}') || fu.includes('{origin}')) {
      if (
        (!fu.startsWith('https://{host}/') && !fu.startsWith('{origin}/')) ||
        fu.startsWith('https://{host}//') ||
        fu.startsWith('{origin}//')
      ) {
        throw new Error(`${ctxPath}.fetchUrl: {host}/{origin} must be bound strictly to https://{host}/... or {origin}/... (M2)`);
      }
      const restAfterOrigin = fu.startsWith('https://{host}/') ? fu.slice('https://{host}/'.length) : fu.slice('{origin}/'.length);
      if (restAfterOrigin.includes('{origin}')) {
        throw new Error(`${ctxPath}.fetchUrl: {origin} must not appear more than once in "${fu}" (M2)`);
      }
      const dynSample = fu
        .replace(/^https:\/\/\{host\}\//, 'https://example.com/')
        .replace(/^\{origin\}\//, 'https://example.com/')
        .replace(/\{[A-Za-z0-9_]+\}/g, 'sample');
      if (!isSafePublicHost(dynSample) || new URL(dynSample).hostname.toLowerCase() !== 'example.com') {
        throw new Error(`${ctxPath}.fetchUrl: failed same-origin public HTTPS check ("${fu}")`);
      }
    }
    if (!fu.startsWith('https://{host}/') && !fu.startsWith('{origin}/')) {
      const sample = fu.replace(/\{[A-Za-z0-9_]+\}/g, 'sample');
      if (!isSafePublicHost(sample)) {
        throw new Error(`${ctxPath}.fetchUrl: failed public HTTPS host check ("${fu}")`);
      }
      const targetHost = new URL(sample).hostname.toLowerCase().replace(/\.+$/, '');
      const targetReg = getRegistrableDomain(targetHost);
      const manifestRegs = claimedRegistrableDomains(manifest.domains);
      const approvedCross = APPROVED_CROSS_DOMAIN_TWIN_HOSTS.get(manifest.id);
      if (
        (!targetReg || !manifestRegs.has(targetReg)) &&
        !(approvedCross && approvedCross.has(targetHost))
      ) {
        throw new Error(
          `${ctxPath}.fetchUrl: cross-domain twin host "${targetHost}" does not match manifest registrable domains and is not in APPROVED_CROSS_DOMAIN_TWIN_HOSTS (H7)`,
        );
      }
    }
  }
}

export function validateManifest(m, fileLabel, options = {}) {
  const prevMeta = activeValidationMeta;
  const meta = {
    fileLabel,
    locIndex: options.locIndex ?? null,
    layout: options.layout ?? 'legacy',
    expectedCategory: options.expectedCategory ?? null,
    expectedId: options.expectedId ?? null,
    repoRoot: options.repoRoot !== undefined ? options.repoRoot : repoRoot,
  };
  activeValidationMeta = meta;
  try {
    return validateManifestInner(m, fileLabel, meta);
  } finally {
    activeValidationMeta = prevMeta;
  }
}

function hasLegacyExtractGoMode(ext) {
  return Boolean(ext && (ext.commerceMode || ext.jsonMode || ext.textMode || ext.icimsPortal));
}

function validateManifestInner(m, fileLabel, meta) {
  const assertStringArray = (val, fieldPath) => {
    if (!Array.isArray(val) || !val.every((x) => typeof x === 'string')) {
      throw new Error(`${fieldPath}: must be string[]`);
    }
  };
  assertAllowedKeys(m, SCHEMA_KEYS.manifest, fileLabel);
  if (typeof m.id !== 'string' || !VALID_ID_RE.test(m.id)) {
    throw new Error(`${fileLabel}: invalid id "${m.id}"`);
  }
  if (typeof m.name !== 'string' || m.name.trim().length < 2) {
    throw new Error(`${fileLabel}: missing name`);
  }
  if (!VALID_CATEGORIES.has(m.category)) {
    const loc = formatLocPrefix(fileLabel, fileLabel, meta.locIndex, 'category', true);
    throw new Error(`${loc}: invalid category "${m.category}"${formatDidYouMean(m.category, VALID_CATEGORIES)}`);
  }
  if (meta.layout === 'new') {
    if (meta.expectedCategory && m.category !== meta.expectedCategory) {
      throw new Error(`${fileLabel}: directory category "${meta.expectedCategory}" does not match manifest category "${m.category}"`);
    }
    if (meta.expectedId && m.id !== meta.expectedId) {
      throw new Error(`${fileLabel}: directory id "${meta.expectedId}" does not match manifest id "${m.id}"`);
    }
  }
  if (m.dsl !== undefined && m.dsl !== 1 && m.dsl !== 2) {
    const loc = formatLocPrefix(fileLabel, fileLabel, meta.locIndex, 'dsl', true);
    throw new Error(`${loc}: dsl must be 1 or 2 (got "${String(m.dsl)}")`);
  }
  if (typeof m.description !== 'string' || m.description.trim().length < 10) {
    throw new Error(`${fileLabel}: description too short`);
  }
  if (!Array.isArray(m.domains) || m.domains.length === 0 || !m.domains.every((d) => typeof d === 'string' && d.trim())) {
    throw new Error(`${fileLabel}: domains must be non-empty string[]`);
  }
  const seenInManifest = new Set();
  for (const rawPat of m.domains) {
    const pat = normalizeManifestDomainPattern(rawPat);
    if (!pat || !isAsciiPrintable(pat) || /[\s/\\:?#@]/.test(pat) || pat === '*' || pat === '*.*') {
      throw new Error(`${fileLabel}: invalid or overly broad domain "${rawPat}" (M2)`);
    }
    if (seenInManifest.has(pat)) {
      throw new Error(`${fileLabel}: duplicate domain "${pat}" within manifest "${m.id}" (M2)`);
    }
    seenInManifest.add(pat);
    if (RESERVED_CORE_ATS_DOMAINS.has(pat)) {
      throw new Error(`${fileLabel}: domain "${rawPat}" is reserved by a built-in core ATS adapter and cannot be hijacked`);
    }
    if (pat.includes('*')) {
      if (pat.startsWith('*.') && !pat.slice(2).includes('*')) {
        const suffix = pat.slice(2);
        const isBuiltInShopify = m.id === 'shopify' && pat === '*.myshopify.com';
        if (!isBuiltInShopify && (isPublicOrPrivateSuffix(suffix) || hasPrivateSharedHostingSuffix(suffix))) {
          throw new Error(`${fileLabel}: overly broad TLD/eTLD/hosting wildcard "${rawPat}" is forbidden (M2)`);
        }
      }
      if (!APPROVED_WILDCARD_DOMAIN_PATTERNS.has(pat)) {
        throw new Error(
          `${fileLabel}: unapproved wildcard domain "${rawPat}" is forbidden — must be explicitly allowlisted in APPROVED_WILDCARD_DOMAIN_PATTERNS`,
        );
      }
    } else if (isPublicOrPrivateSuffix(pat) || hasPrivateSharedHostingSuffix(pat)) {
      throw new Error(`${fileLabel}: public or private shared-hosting suffix in domain "${rawPat}" is forbidden (H7)`);
    }
  }
  if (!Array.isArray(m.exampleUrls) || m.exampleUrls.length === 0 || !m.exampleUrls.every((u) => typeof u === 'string' && u.startsWith('https://'))) {
    throw new Error(`${fileLabel}: exampleUrls must be non-empty https:// string[]`);
  }
  if (m.auth_mode !== undefined && (typeof m.auth_mode !== 'string' || !VALID_AUTH_MODES.has(m.auth_mode))) {
    const loc = formatLocPrefix(fileLabel, fileLabel, meta.locIndex, 'auth_mode', true);
    throw new Error(`${loc}: auth_mode must be one of [${[...VALID_AUTH_MODES].join(', ')}] (got "${String(m.auth_mode)}")${formatDidYouMean(m.auth_mode, VALID_AUTH_MODES)}`);
  }
  if (m.requires_page_key_opt_in !== undefined && typeof m.requires_page_key_opt_in !== 'boolean') {
    throw new Error(`${fileLabel}.requires_page_key_opt_in: must be boolean`);
  }
  if (
    m.user_agent_profile !== undefined &&
    (!isAsciiPrintable(m.user_agent_profile) || m.user_agent_profile.length > 128)
  ) {
    throw new Error(`${fileLabel}.user_agent_profile: must be a printable ASCII string (<= 128 chars)`);
  }
  if (
    m.min_interval_ms !== undefined &&
    (!Number.isInteger(m.min_interval_ms) || m.min_interval_ms < 0 || m.min_interval_ms > 604_800_000)
  ) {
    throw new Error(`${fileLabel}.min_interval_ms: must be an integer between 0 and 604800000`);
  }
  if (
    m.max_cache_ttl_ms !== undefined &&
    (!Number.isInteger(m.max_cache_ttl_ms) || m.max_cache_ttl_ms < 0 || m.max_cache_ttl_ms > 604_800_000)
  ) {
    throw new Error(`${fileLabel}.max_cache_ttl_ms: must be an integer between 0 and 604800000`);
  }
  if (
    m.max_concurrent !== undefined &&
    (!Number.isInteger(m.max_concurrent) || m.max_concurrent < 0 || m.max_concurrent > 100)
  ) {
    throw new Error(`${fileLabel}.max_concurrent: must be an integer between 0 and 100`);
  }
  if (m.hashRoutes !== undefined && typeof m.hashRoutes !== 'boolean') {
    throw new Error(`${fileLabel}.hashRoutes: must be boolean`);
  }
  if (m.completeOutput !== undefined && typeof m.completeOutput !== 'boolean') {
    throw new Error(`${fileLabel}.completeOutput: must be boolean`);
  }
  if (m.strict_robots !== undefined && typeof m.strict_robots !== 'boolean') {
    throw new Error(`${fileLabel}.strict_robots: must be boolean`);
  }
  if (m.detect_only !== undefined) {
    assertAllowedKeys(m.detect_only, SCHEMA_KEYS.detectOnly, `${fileLabel}.detect_only`);
    for (const sField of ['official_api', 'recommended_mcp', 'handoff_adapter', 'reason', 'guidance']) {
      if (m.detect_only[sField] !== undefined && typeof m.detect_only[sField] !== 'string') {
        throw new Error(`${fileLabel}.detect_only.${sField}: must be string`);
      }
    }
    if (
      m.detect_only.handoff_adapter !== undefined &&
      m.detect_only.handoff_adapter !== '' &&
      !VALID_ID_RE.test(m.detect_only.handoff_adapter)
    ) {
      throw new Error(`${fileLabel}.detect_only.handoff_adapter: invalid adapter id "${m.detect_only.handoff_adapter}"`);
    }
    if (m.detect_only.allow_json_ld_fallback !== undefined && typeof m.detect_only.allow_json_ld_fallback !== 'boolean') {
      throw new Error(`${fileLabel}.detect_only.allow_json_ld_fallback: must be boolean`);
    }
  }

  // A top-level dslV2 next to routes[] (and no single-route fields) is the routes' shared spec
  // (PRIMITIVES-RFC P35), not the single-route shorthand. Go: manifestSharesRouteDSLV2.
  const sharedRouteSpec = manifestSharesRouteDslV2(m);
  const singleImplCount =
    Number(m.extract !== undefined) + Number(m.dslV2 !== undefined && !sharedRouteSpec) + Number(m.uses !== undefined);
  const hasSingle = Boolean(
    m.match || m.twin || singleImplCount > 0 || m.params !== undefined || m.justification !== undefined,
  );
  if (hasSingle && (m.routes?.length ?? 0) > 0) {
    throw new Error(`${fileLabel}: cannot combine top-level single-route fields with routes[]`);
  }
  if (hasSingle && (!m.match || !m.twin || singleImplCount === 0)) {
    throw new Error(`${fileLabel}: single-route manifest must specify match, twin, and one of extract, dslV2, or uses`);
  }
  if (singleImplCount > 1) {
    throw new Error(`${fileLabel}: single-route manifest cannot combine uses, extract, and dslV2 (mutual exclusion)`);
  }
  if (hasSingle) {
    validateMatch(m.match, `${fileLabel}.match`);
    validateTwin(m, m.twin, `${fileLabel}.twin`);
    if (m.extract !== undefined) {
      if (meta.layout === 'new' && hasLegacyExtractGoMode(m.extract)) {
        throw new Error(
          `${fileLabel}: adapters/<category>/<id>/adapter.yaml routes must declare Go formatters via uses: rather than legacy extract modes`,
        );
      }
      validateExtract(m.extract, `${fileLabel}.extract`);
    } else if (m.dslV2 !== undefined) {
      validateDslV2Spec(m.dslV2, `${fileLabel}.dslV2`, assertAllowedKeys, 0, meta);
    } else if (m.uses !== undefined) {
      validateRouteUsesSpec({
        uses: m.uses,
        params: m.params,
        justification: m.justification,
        isHtml: false,
        twinKind: m.twin.kind,
        ctxPath: fileLabel,
        validHtmlModes: VALID_HTML_MODES,
        repoRoot: meta.repoRoot,
        manifestCategory: m.category,
        manifestId: m.id,
        meta,
      });
    }
  }
  if (sharedRouteSpec) {
    if (m.dsl !== 2) {
      throw new Error(`${fileLabel}: ${SHARED_ROUTE_DSLV2_ERRORS.needsDsl2}`);
    }
    const usedByTwin = Array.isArray(m.routes) && m.routes.some((r) => routeInheritsSharedDslV2(r));
    const usedByHtml = Array.isArray(m.htmlRoutes) && m.htmlRoutes.some((hr) => htmlRouteInheritsSharedDslV2(hr));
    if (!usedByTwin && !usedByHtml) {
      throw new Error(`${fileLabel}: ${SHARED_ROUTE_DSLV2_ERRORS.unused}`);
    }
    validateDslV2Spec(m.dslV2, `${fileLabel}.dslV2`, assertAllowedKeys, 0, meta);
  }
  for (const [i, r] of (m.routes ?? []).entries()) {
    const rPath = `${fileLabel}.routes[${i}]`;
    assertAllowedKeys(r, SCHEMA_KEYS.route, rPath);
    const implCount =
      Number(r.extract !== undefined) + Number(r.dslV2 !== undefined) + Number(r.uses !== undefined);
    if (implCount === 0 && sharedRouteSpec) {
      // Inherits the manifest's shared dslV2 (validated once above).
      validateMatch(r.match, `${rPath}.match`);
      validateTwin(m, r.twin, `${rPath}.twin`);
      if (r.params !== undefined || r.justification !== undefined) {
        throw new Error(`${rPath}: params/justification require uses`);
      }
      continue;
    }
    if (implCount === 0) {
      throw new Error(`${rPath}: must specify one of extract, dslV2, or uses`);
    }
    if (implCount > 1) {
      throw new Error(`${rPath}: cannot combine uses, extract, and dslV2 (mutual exclusion)`);
    }
    validateMatch(r.match, `${rPath}.match`);
    validateTwin(m, r.twin, `${rPath}.twin`);
    if (r.extract !== undefined) {
      if (meta.layout === 'new' && hasLegacyExtractGoMode(r.extract)) {
        throw new Error(
          `${rPath}: adapters/<category>/<id>/adapter.yaml routes must declare Go formatters via uses: rather than legacy extract modes`,
        );
      }
      validateExtract(r.extract, `${rPath}.extract`);
    } else if (r.dslV2 !== undefined) {
      validateDslV2Spec(r.dslV2, `${rPath}.dslV2`, assertAllowedKeys, 0, meta);
    } else if (r.uses !== undefined) {
      validateRouteUsesSpec({
        uses: r.uses,
        params: r.params,
        justification: r.justification,
        isHtml: false,
        twinKind: r.twin.kind,
        ctxPath: rPath,
        validHtmlModes: VALID_HTML_MODES,
        repoRoot: meta.repoRoot,
        manifestCategory: m.category,
        manifestId: m.id,
        meta,
      });
    }
  }
  for (const [i, hr] of (m.htmlRoutes ?? []).entries()) {
    const hrPath = `${fileLabel}.htmlRoutes[${i}]`;
    assertAllowedKeys(hr, SCHEMA_KEYS.htmlRoute, hrPath);
    if (hr.id !== undefined && !VALID_ID_RE.test(hr.id)) {
      throw new Error(`${hrPath}.id: invalid "${hr.id}"`);
    }
    if (hr.mode !== undefined && hr.uses !== undefined) {
      throw new Error(`${hrPath}: cannot set both mode and uses (mutual exclusion)`);
    }
    if (hr.mode === undefined && hr.uses === undefined) {
      throw new Error(`${hrPath}: must specify either mode (for pure-data HTML DSL) or uses (for Go formatter)`);
    }
    if (hr.uses !== undefined) {
      if (hr.dslV2 !== undefined) {
        throw new Error(`${hrPath}: cannot combine uses and dslV2 (mutual exclusion)`);
      }
      validateRouteUsesSpec({
        uses: hr.uses,
        params: hr.params,
        justification: hr.justification,
        isHtml: true,
        twinKind: '',
        ctxPath: hrPath,
        validHtmlModes: VALID_HTML_MODES,
        repoRoot: meta.repoRoot,
        manifestCategory: m.category,
        manifestId: m.id,
        meta,
      });
    } else {
      if (typeof hr.mode !== 'string' || !VALID_HTML_MODES.has(hr.mode)) {
        const loc = formatLocPrefix(fileLabel, hrPath, meta.locIndex, 'mode', true);
        throw new Error(
          `${loc} (${hrPath}.mode): must be one of [${[...VALID_HTML_MODES].join(', ')}] (got "${String(hr.mode)}")${formatDidYouMean(hr.mode, VALID_HTML_MODES)}`,
        );
      }
      if (hr.mode === 'dsl_v2') {
        if (hr.dslV2 === undefined) {
          if (!sharedRouteSpec) {
            throw new Error(`${hrPath}.dslV2: required when mode is "dsl_v2"`);
          }
          if (hr.params !== undefined || hr.justification !== undefined) {
            throw new Error(`${hrPath}: params/justification require uses`);
          }
        } else {
          validateDslV2Spec(hr.dslV2, `${hrPath}.dslV2`, assertAllowedKeys, 0, meta);
        }
      } else if (hr.dslV2 !== undefined) {
        throw new Error(`${hrPath}.dslV2: requires mode: "dsl_v2"`);
      }
      if (
        meta.layout === 'new' &&
        (!PURE_DATA_HTML_MODES.has(hr.mode) || (hr.mode === 'embedded_json' && hasLegacyExtractGoMode(hr.extract)))
      ) {
        throw new Error(
          `${hrPath}: adapters/<category>/<id>/adapter.yaml Go-backed HTML routes must set uses: (e.g. "legacy/${hr.mode}") and omit mode`,
        );
      }
    }
    for (const arrField of ['jsonLdTypes', 'requireVars', 'requireBulletsOrVars', 'linkTemplates']) {
      if (hr[arrField] !== undefined) {
        assertStringArray(hr[arrField], `${hrPath}.${arrField}`);
      }
    }
    if (hr.match !== undefined || hr.uses === undefined) {
      validateMatch(hr.match, `${hrPath}.match`);
    }
    if (hr.vars) {
      for (const [vk, vs] of Object.entries(hr.vars)) {
        assertAllowedKeys(vs, SCHEMA_KEYS.htmlVar, `${fileLabel}.htmlRoutes[${i}].vars.${vk}`);
        for (const varArrField of [
          'jsonLdPaths',
          'embeddedPaths',
          'metaKeys',
          'cssText',
          'cssHtmlToMd',
          'whenVars',
          'whenAnyVars',
        ]) {
          if (vs[varArrField] !== undefined) {
            assertStringArray(vs[varArrField], `${fileLabel}.htmlRoutes[${i}].vars.${vk}.${varArrField}`);
          }
        }
        if (vs.cssAttr !== undefined) {
          if (
            !vs.cssAttr ||
            typeof vs.cssAttr !== 'object' ||
            Array.isArray(vs.cssAttr) ||
            typeof vs.cssAttr.selector !== 'string' ||
            typeof vs.cssAttr.attr !== 'string'
          ) {
            throw new Error(`${fileLabel}.htmlRoutes[${i}].vars.${vk}.cssAttr: must be { selector: string, attr: string }`);
          }
        }
        if (vs.cssAllText !== undefined) {
          if (
            !vs.cssAllText ||
            typeof vs.cssAllText !== 'object' ||
            Array.isArray(vs.cssAllText) ||
            typeof vs.cssAllText.selector !== 'string'
          ) {
            throw new Error(`${fileLabel}.htmlRoutes[${i}].vars.${vk}.cssAllText: must be { selector: string, ... }`);
          }
        }
      }
    }
    for (const [bi, b] of (hr.bullets ?? []).entries()) {
      assertAllowedKeys(b, SCHEMA_KEYS.bullet, `${fileLabel}.htmlRoutes[${i}].bullets[${bi}]`);
      if (typeof b.label === 'string' && /[{}]/.test(b.label)) {
        throw new Error(`${fileLabel}.htmlRoutes[${i}].bullets[${bi}].label: template variables ({...}) are forbidden in labels`);
      }
    }
    // Go decodes htmlRoutes[].sections into {heading, textVar} only, with unknown fields disallowed: any other key would
    // compile here and then stop Go (and the WASM engine) from loading compiled.json, taking every adapter down.
    for (const [si, sec] of (hr.sections ?? []).entries()) {
      assertAllowedKeys(sec, new Set(['heading', 'textVar']), `${fileLabel}.htmlRoutes[${i}].sections[${si}]`);
      if (typeof sec.heading !== 'string' || typeof sec.textVar !== 'string') {
        throw new Error(`${fileLabel}.htmlRoutes[${i}].sections[${si}]: heading and textVar must be strings`);
      }
    }
    if (hr.extract) {
      validateExtract(hr.extract, `${fileLabel}.htmlRoutes[${i}].extract`);
    }
    if (hr.xml) {
      assertAllowedKeys(hr.xml, SCHEMA_KEYS.xml, `${fileLabel}.htmlRoutes[${i}].xml`);
    }
  }
  if (m.catalog) {
    assertAllowedKeys(m.catalog, SCHEMA_KEYS.catalog, `${fileLabel}.catalog`);
    if (typeof m.catalog.platform !== 'string' || !VALID_CATALOG_PLATFORMS.has(m.catalog.platform)) {
      const loc = formatLocPrefix(fileLabel, `${fileLabel}.catalog`, meta.locIndex, 'platform', true);
      throw new Error(
        `${loc} (${fileLabel}.catalog.platform): must be "shopify" or "woocommerce" (got "${String(m.catalog.platform)}")${formatDidYouMean(m.catalog.platform, VALID_CATALOG_PLATFORMS)}`,
      );
    }
  }

  const totalRoutes =
    (hasSingle ? 1 : 0) +
    (m.routes?.length ?? 0) +
    (m.htmlRoutes?.length ?? 0) +
    (m.catalog ? 1 : 0) +
    (m.detect_only ? 1 : 0);
  if (totalRoutes === 0) {
    throw new Error(`${fileLabel}: manifest defines no routes, htmlRoutes, catalog, or detect_only`);
  }
  validateManifestTemplateLiteralsJs(m, fileLabel);
}

/**
 * Parses a YAML manifest string with `LineCounter` + strict YAML 1.2 Core AST safety and validates it with exact `line:col` + Levenshtein hints.
 */
export function parseAndValidateManifestYaml(rawYaml, fileLabel = 'adapter.yaml', options = {}) {
  const lineCounter = new LineCounter();
  const doc = parseDocument(String(rawYaml ?? ''), {
    maxAliasCount: 0,
    merge: false,
    uniqueKeys: true,
    schema: 'core',
    lineCounter,
  });
  if (doc.errors.length > 0) {
    const first = doc.errors[0];
    const lp = Array.isArray(first.pos) && typeof first.pos[0] === 'number' ? lineCounter.linePos(first.pos[0]) : null;
    const prefix = lp ? `${fileLabel}:${lp.line}:${lp.col}` : fileLabel;
    throw new Error(`${prefix}: YAML syntax error: ${first.message}`);
  }
  checkAstSafety(doc.contents, fileLabel);
  const locIndex = buildYamlAstLocationIndex(doc, lineCounter);
  const obj = doc.toJS({ maxAliasCount: 0 });
  validateManifest(obj, fileLabel, { ...options, locIndex });
  return { obj, locIndex };
}

export function getCanonicalAdapterSchemaJson() {
  const schemaObj = generateAdapterSchemaObject({
    validCategories: VALID_CATEGORIES,
    validAuthModes: VALID_AUTH_MODES,
    validCatalogPlatforms: VALID_CATALOG_PLATFORMS,
    validHtmlModes: VALID_HTML_MODES,
    schemaKeys: SCHEMA_KEYS,
    repoRoot,
  });
  return `${JSON.stringify(schemaObj, null, 2)}\n`;
}

export function validateManifestSet(manifestEntries) {
  const seenIds = new Set();
  const twinOwnerById = new Map();
  const exactOwners = new Map();
  const wildcardOwners = new Map();
  const wildcardClaims = [];
  const catalogOwnerByPlatform = new Map();

  for (const entry of manifestEntries) {
    const { obj, label } = entry;
    validateManifest(obj, label, {
      locIndex: entry.locIndex ?? null,
      layout: entry.layout ?? 'legacy',
      expectedCategory: entry.expectedCategory ?? null,
      expectedId: entry.expectedId ?? null,
      repoRoot: entry.repoRoot,
    });

    if (seenIds.has(obj.id)) {
      throw new Error(`${label}: duplicate manifest id "${obj.id}" (M2)`);
    }
    seenIds.add(obj.id);

    for (const rawDomain of obj.domains) {
      const normDomain = normalizeManifestDomainPattern(rawDomain);
      if (normDomain.includes('*')) {
        const prevWildOwner = wildcardOwners.get(normDomain);
        if (prevWildOwner && prevWildOwner !== obj.id) {
          throw new Error(
            `${label}: wildcard domain "${normDomain}" overlaps "${normDomain}" already claimed by manifest "${prevWildOwner}" (H7)`,
          );
        }
        for (const [prevExact, prevOwner] of exactOwners.entries()) {
          if (prevOwner === obj.id) continue;
          if (matchesApprovedWildcard(normDomain, prevExact) && !isExemptSapAtsExactClaim(obj.id, normDomain, prevOwner, prevExact)) {
            throw new Error(
              `${label}: wildcard "${normDomain}" overlaps exact domain "${prevExact}" already claimed by manifest "${prevOwner}" (H7)`,
            );
          }
        }
        for (const prevWild of wildcardClaims) {
          if (prevWild.id === obj.id) continue;
          if (matchesApprovedWildcard(normDomain, prevWild.pattern) || matchesApprovedWildcard(prevWild.pattern, normDomain)) {
            throw new Error(
              `${label}: wildcard "${normDomain}" overlaps "${prevWild.pattern}" already claimed by manifest "${prevWild.id}" (H7)`,
            );
          }
        }
        wildcardOwners.set(normDomain, obj.id);
        wildcardClaims.push({ id: obj.id, pattern: normDomain });
      } else {
        const prevExactOwner = exactOwners.get(normDomain);
        if (
          prevExactOwner &&
          prevExactOwner !== obj.id &&
          !isExemptPathDisjointExactClaim(prevExactOwner, obj.id, normDomain)
        ) {
          throw new Error(
            `${label}: duplicate domain "${normDomain}" overlaps claim by manifest "${prevExactOwner}" (M2)`,
          );
        }
        for (const prevWild of wildcardClaims) {
          if (prevWild.id === obj.id) continue;
          if (matchesApprovedWildcard(prevWild.pattern, normDomain) && !isExemptSapAtsExactClaim(prevWild.id, prevWild.pattern, obj.id, normDomain)) {
            throw new Error(
              `${label}: domain "${normDomain}" overlaps "${prevWild.pattern}" already claimed by manifest "${prevWild.id}" (H7 cross-manifest collision)`,
            );
          }
        }
        exactOwners.set(normDomain, obj.id);
      }
    }

    if (obj.catalog !== undefined) {
      const plat = String(obj.catalog.platform ?? '').trim().toLowerCase();
      if (!VALID_CATALOG_PLATFORMS.has(plat)) {
        throw new Error(`${label}: unsupported catalog platform "${String(obj.catalog.platform)}"`);
      }
      const prevCatOwner = catalogOwnerByPlatform.get(plat);
      if (prevCatOwner && prevCatOwner !== obj.id) {
        throw new Error(`${label}: catalog platform "${plat}" already claimed by manifest "${prevCatOwner}"`);
      }
      catalogOwnerByPlatform.set(plat, obj.id);
    }

    const routes = obj.routes?.length ? obj.routes : obj.match && obj.twin ? [{ twin: obj.twin }] : [];
    for (const r of routes) {
      const tid = r.twin.id || obj.id;
      const prev = twinOwnerById.get(tid);
      if (prev && prev !== obj.id) {
        throw new Error(`${label}: duplicate twin id "${tid}" already owned by "${prev}" (M2)`);
      }
      twinOwnerById.set(tid, obj.id);
    }
  }
}

const isMainModule =
  Boolean(process.argv[1]) &&
  resolve(process.argv[1]).replace(/\\/g, '/').endsWith('/compile-manifests.mjs') &&
  import.meta.url === pathToFileURL(resolve(process.argv[1])).href;

if (isMainModule) {
  const discoveredFiles = discoverManifestFiles(repoRoot);

  if (discoveredFiles.length === 0) {
    console.error(`No .yaml manifests found in ${manifestsDir} or internal/extract/adapters/`);
    process.exit(1);
  }

  const parsedEntries = [];
  for (const item of discoveredFiles) {
    const raw = readFileSync(item.fullPath, 'utf8');
    const lineCounter = new LineCounter();
    const doc = parseDocument(raw, {
      maxAliasCount: 0,
      merge: false,
      uniqueKeys: true,
      schema: 'core',
      lineCounter,
    });
    if (doc.errors.length > 0) {
      const first = doc.errors[0];
      const lp = Array.isArray(first.pos) && typeof first.pos[0] === 'number' ? lineCounter.linePos(first.pos[0]) : null;
      const prefix = lp ? `${item.label}:${lp.line}:${lp.col}` : item.label;
      throw new Error(`${prefix}: YAML syntax error: ${first.message}`);
    }
    checkAstSafety(doc.contents, item.label);
    const locIndex = buildYamlAstLocationIndex(doc, lineCounter);
    const obj = doc.toJS({ maxAliasCount: 0 });
    parsedEntries.push({
      obj,
      label: item.label,
      locIndex,
      layout: item.layout,
      expectedCategory: item.expectedCategory,
      expectedId: item.expectedId,
      readmePath: item.readmePath,
    });
  }

  // Deterministic canonical sort order across both layouts (`<id>.yaml` preserves prefix precedence e.g. `shopify-hydrogen` before `shopify`).
  parsedEntries.sort((a, b) =>
    `${String(a.obj?.id ?? a.label)}.yaml`.localeCompare(`${String(b.obj?.id ?? b.label)}.yaml`),
  );

  validateManifestSet(parsedEntries);
  for (const { obj, label } of parsedEntries) {
    if (obj.auth_mode === 'detect-only' || obj.detect_only !== undefined) {
      throw new Error(`${label}: detect-only manifests are retired in Round 2 (zero detect-only manifests allowed in compiled.json)`);
    }
  }
  const manifests = parsedEntries.map((e) => e.obj);
  const canonicalJson = `${JSON.stringify({ version: 2, manifests })}\n`;
  const canonicalGzip = deterministicGzip(canonicalJson);
  const canonicalSchemaJson = getCanonicalAdapterSchemaJson();
  const invIndex = loadInventoryIndex(repoRoot);

  if (checkOnly) {
    const existing = existsSync(outPath) ? readFileSync(outPath, 'utf8').replace(/\r\n/g, '\n') : '';
    if (existing !== canonicalJson) {
      console.error('internal/extract/manifests/compiled.json is out of date. Run: npm run adapter:compile');
      process.exit(1);
    }
    if (!existsSync(outGzipPath) || !readFileSync(outGzipPath).equals(canonicalGzip)) {
      console.error('internal/extract/manifests/compiled.json.gz is out of date. Run: npm run adapter:compile');
      process.exit(1);
    }
    const existingSchema = existsSync(schemaOutPath) ? readFileSync(schemaOutPath, 'utf8').replace(/\r\n/g, '\n') : '';
    if (existingSchema !== canonicalSchemaJson) {
      console.error('docs/adapters/adapter.schema.json is out of date. Run: npm run adapter:compile');
      process.exit(1);
    }
    for (const entry of parsedEntries) {
      if (entry.layout === 'new' && entry.readmePath) {
        const expectedReadme = renderAdapterReadme(entry.obj, { repoRoot, invIndex });
        const actualReadme = existsSync(entry.readmePath)
          ? readFileSync(entry.readmePath, 'utf8').replace(/\r\n/g, '\n')
          : '';
        if (actualReadme !== expectedReadme) {
          console.error(`internal/extract/${entry.label.replace(/\/adapter\.yaml$/, '/README.md')} is out of date. Run: npm run adapter:compile`);
          process.exit(1);
        }
      }
    }
    syncHubGeneratedCopy(canonicalJson);
    console.log(`✔ Verified ${manifests.length} declarative YAML manifests + adapter.schema.json match compiled output.`);
  } else {
    const existing = existsSync(outPath) ? readFileSync(outPath, 'utf8').replace(/\r\n/g, '\n') : '';
    if (existing !== canonicalJson) {
      writeFileSync(outPath, canonicalJson, 'utf8');
    }
    if (!existsSync(outGzipPath) || !readFileSync(outGzipPath).equals(canonicalGzip)) {
      writeFileSync(outGzipPath, canonicalGzip);
    }
    mkdirSync(dirname(schemaOutPath), { recursive: true });
    const existingSchema = existsSync(schemaOutPath) ? readFileSync(schemaOutPath, 'utf8').replace(/\r\n/g, '\n') : '';
    if (existingSchema !== canonicalSchemaJson) {
      writeFileSync(schemaOutPath, canonicalSchemaJson, 'utf8');
    }
    for (const entry of parsedEntries) {
      if (entry.layout === 'new' && entry.readmePath) {
        const expectedReadme = renderAdapterReadme(entry.obj, { repoRoot, invIndex });
        const actualReadme = existsSync(entry.readmePath)
          ? readFileSync(entry.readmePath, 'utf8').replace(/\r\n/g, '\n')
          : '';
        if (actualReadme !== expectedReadme) {
          writeFileSync(entry.readmePath, expectedReadme, 'utf8');
        }
      }
    }
    syncHubGeneratedCopy(canonicalJson);
    console.log(`✔ Compiled ${manifests.length} declarative YAML manifests -> internal/extract/manifests/compiled.json (+ docs/adapters/adapter.schema.json)`);
  }
}
