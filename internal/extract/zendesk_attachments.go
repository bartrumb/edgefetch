package extract

var zendeskAttachmentsSpec = DeclarativeExtractSpec{
	RequireAnyFields: []string{"article_attachments"},
	TitleTemplate:    "Attachments",
	Sections: []DeclarativeSectionSpec{{
		Heading: "Attachments", ArrayPath: "article_attachments", Limit: 25, RequireItemVar: "attUrl", CollectLinkVars: []string{"attUrl"},
		ItemVars: map[string]DeclarativeVarSpec{
			"fileName":  {Paths: []string{"file_name"}, Format: "trim", Trim: true, Default: "Attachment"},
			"attUrl":    {Paths: []string{"content_url"}, RequireHTTPS: true},
			"mimeType":  {Paths: []string{"content_type"}, Trim: true},
			"sizeHuman": {Paths: []string{"size"}, Format: "bytes_human"},
		},
		Columns: []DeclarativeTableColumn{
			{Header: "Attachment", Template: "[{fileName}]({attUrl})"}, {Header: "Type", Template: "{mimeType}"}, {Header: "Size", Template: "{sizeHuman}"},
		},
	}},
}

// FormatZendeskAttachments lists the files of a Zendesk help article from its /attachments.json. It reports false when
// the article has none.
func FormatZendeskAttachments(body, pageURL string) (*DeclarativeFormattedDoc, bool) {
	doc, ok := FormatJSONWithExtractSpec(body, zendeskAttachmentsSpec, nil, pageURL)
	if !ok || len(doc.Links) == 0 {
		return nil, false
	}
	return doc, true
}
