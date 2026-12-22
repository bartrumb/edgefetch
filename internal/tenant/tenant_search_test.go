package tenant

import "testing"

func TestReadCollectionSearch(t *testing.T) {
	plan, refusal := ReadCollectionSearch("docs", "owner", "POST", false,
		map[string]string{"q": "from-query", "limit": "5"},
		map[string]any{"query": "from-body", "limit": float64(20), "visibility": "private"},
	)
	if refusal != nil {
		t.Fatalf("unexpected refusal: %+v", refusal)
	}
	if plan.Query != "from-body" || plan.Limit != 20 || !plan.IsPrivate || plan.Collection.Key != "private:owner:docs" || plan.Collection.Name != "docs" {
		t.Fatalf("unexpected plan: %+v", plan)
	}

	_, ref := ReadCollectionSearch("private:other:docs", "owner", "GET", false, map[string]string{"q": "x"}, nil)
	if ref == nil || ref.Status != 403 || ref.Code != "forbidden_collection" {
		t.Fatalf("expected 403 forbidden_collection, got %+v", ref)
	}
}
