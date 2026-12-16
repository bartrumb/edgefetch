package extract

// ── #208 Laserfiche WebLink public document portals ─────────────────────────────────────────
//
// WebLink's HTML pages sit behind a CookieCheck.aspx redirect, while the JSON services
// (DocumentService.aspx/GetBasicDocumentInfo, FolderListingService.aspx/GetFolderListing2) are formatted
// by pure-data dslV2 routes in internal/extract/adapters/public-records/laserfiche-weblink/adapter.yaml.
