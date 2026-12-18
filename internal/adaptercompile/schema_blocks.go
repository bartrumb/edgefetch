package adaptercompile

// JSON Schema for rules between keys. Each lets an editor show what manifest.go and internal/extract check.

// justifyFormatter asks for a justification beside a Go formatter that is not `legacy/...`.
const justifyFormatter = `{
	"if": {"required": ["uses"], "properties": {"uses": {"type": "string", "pattern": "^(shared|engines|self)/"}}},
	"then": {"required": ["justification"]}
}`

// oneImplementation lists the three ways to set exactly one of extract, dslV2 and uses.
const oneImplementation = `
	{"required": ["extract"], "not": {"anyOf": [{"required": ["dslV2"]}, {"required": ["uses"]}]}},
	{"required": ["dslV2"], "not": {"anyOf": [{"required": ["extract"]}, {"required": ["uses"]}]}},
	{"required": ["uses"], "not": {"anyOf": [{"required": ["extract"]}, {"required": ["dslV2"]}]}}`

// noImplementation matches a route that sets none of them, so it uses the manifest's dslV2.
const noImplementation = `{"not": {"anyOf": [{"required": ["extract"]}, {"required": ["dslV2"]}, {"required": ["uses"]}]}}`

// noHTMLSpec matches a dsl_v2 page route without a dslV2 of its own.
const noHTMLSpec = `{
	"required": ["mode"],
	"properties": {"mode": {"const": "dsl_v2"}},
	"not": {"anyOf": [{"required": ["dslV2"]}, {"required": ["uses"]}]}
}`

const (
	hasRoutes     = `{"required": ["routes"], "properties": {"routes": {"minItems": 1}}}`
	hasHTMLRoutes = `{"required": ["htmlRoutes"], "properties": {"htmlRoutes": {"minItems": 1}}}`

	someRouteShares     = `{"required": ["routes"], "properties": {"routes": {"contains": ` + noImplementation + `}}}`
	someHTMLRouteShares = `{"required": ["htmlRoutes"], "properties": {"htmlRoutes": {"contains": ` + noHTMLSpec + `}}}`
)

const routeKeysTogether = `{"oneOf": [` + oneImplementation + `, ` + noImplementation + `], "allOf": [` + justifyFormatter + `]}`

const htmlRouteKeysTogether = `{
	"oneOf": [
		{"required": ["mode"], "not": {"required": ["uses"]}},
		{"required": ["uses"], "not": {"anyOf": [{"required": ["mode"]}, {"required": ["dslV2"]}]}}
	],
	"allOf": [
		` + justifyFormatter + `,
		{
			"if": {"required": ["mode"]},
			"then": {
				"required": ["match"],
				"if": {"properties": {"mode": {"not": {"const": "dsl_v2"}}}},
				"then": {"not": {"required": ["dslV2"]}}
			}
		}
	]
}`

const manifestKeysTogether = `[
	{"anyOf": [{"required": ["match", "twin"]}, ` + hasRoutes + `, ` + hasHTMLRoutes + `, {"required": ["catalog"]}]},
	{
		"if": {"anyOf": [
			{"required": ["match"]},
			{"required": ["twin"]},
			{"required": ["extract"]},
			{"required": ["dslV2"], "not": {"anyOf": [` + hasRoutes + `, ` + hasHTMLRoutes + `]}},
			{"required": ["uses"]},
			{"required": ["params"]},
			{"required": ["justification"]}
		]},
		"then": {"required": ["match", "twin"], "not": ` + hasRoutes + `, "oneOf": [` + oneImplementation + `]}
	},
	{
		"if": {
			"required": ["dslV2"],
			"anyOf": [` + hasRoutes + `, ` + hasHTMLRoutes + `],
			"not": {"anyOf": [{"required": ["match"]}, {"required": ["twin"]}]}
		},
		"then": {
			"required": ["dsl"],
			"properties": {"dsl": {"const": 2}},
			"anyOf": [` + someRouteShares + `, ` + someHTMLRouteShares + `]
		}
	},
	{"if": ` + someRouteShares + `, "then": {"required": ["dslV2"]}},
	{"if": ` + someHTMLRouteShares + `, "then": {"required": ["dslV2"]}},
	` + justifyFormatter + `
]`
