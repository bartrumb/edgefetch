package adaptercompile

import "github.com/bartrumb/edgefetch/v2/internal/extract"

// Host says what the domain rules make of one host name. `npm run adapter:propose` asks for it.
type Host struct {
	// Registrable is the domain that someone can register, such as "example.co.uk". A public suffix has none.
	Registrable string `json:"registrable"`
	// SharedHosting hosts belong to customers of a hosting service, such as "acme.github.io".
	SharedHosting bool `json:"sharedHosting"`
	// Wildcards are the wildcard domains of adapters and of the built-in job boards that cover the host.
	Wildcards []string `json:"wildcards"`
}

// DescribeHost looks up one host name.
func DescribeHost(host string) Host {
	return Host{
		Registrable:   extract.GetRegistrableDomain(host),
		SharedHosting: extract.HasPrivateSharedHostingSuffix(host),
		Wildcards:     extract.WildcardsCovering(host),
	}
}
