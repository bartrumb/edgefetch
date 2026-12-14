package extract

import "testing"

// A home page or product list names the sizes of many products. The v2.8.58 live check found them reported as the specs
// of a single product called "Products".
func TestLiveCheck2858ListsAreNotProducts(t *testing.T) {
	brake := `<html><head><title>Disc brakes</title></head><body><main><h1>Products</h1><p>4-piston and 2-piston calipers for 180 mm, 203 mm and 220 mm rotors, all running on mineral oil for long descents and wet days.</p></main></body></html>`
	tire := `<html><head><title>Bike tires</title></head><body><main><h1>Bike tires</h1><p>Sizes 64-622, 55-622 and 60-584 with a folding bead, tubeless ready, in several compounds for trail and road riding.</p></main></body></html>`
	for _, tc := range []struct {
		id, body, url string
		claimed       bool
	}{
		{"bicycle-brake-docs", brake, "https://trpcycling.com/collections/all", false},
		{"bicycle-brake-docs", brake, "https://trpcycling.com/collections/all?page=2", false},
		{"bicycle-brake-docs", brake, "https://www.tektro.com/products.php", false},
		{"bicycle-brake-docs", brake, "https://www.tektro.com/products.php/category/7", false},
		{"bicycle-brake-docs", brake, "https://magura.com/", false},
		{"bicycle-brake-docs", brake, "https://www.tektro.com/products.php/product/336", true},
		{"bicycle-brake-docs", brake, "https://trpcycling.com/products/a-brake", true},
		{"bicycle-brake-docs", brake, "https://trpcycling.com/collections/brakes/products/a-brake", true},
		{"bicycle-brake-docs", brake, "https://magura.com/product/mt7-pro/", true},
		{"bicycle-tire-specs", tire, "https://www.schwalbetires.com/", false},
		{"bicycle-tire-specs", tire, "https://www.maxxis.com/us/", false},
		{"bicycle-tire-specs", tire, "https://www.schwalbetires.com/Magic-Mary-11654598.01", true},
		{"bicycle-tire-specs", tire, "https://www.maxxis.com/us/tire/minion-dhf/", true},
	} {
		if got := ApplyAdapterDSLV2HTML(tc.id, tc.body, tc.url) != nil; got != tc.claimed {
			t.Errorf("%s claims %s = %v, want %v", tc.id, tc.url, got, tc.claimed)
		}
	}
}
