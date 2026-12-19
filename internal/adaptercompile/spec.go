package adaptercompile

// checkSpec reports a branch of a dslV2 that writes nothing. A branch takes the emit of the defaults above it.
func (p *problems) checkSpec(path string, s *object, hasEmit bool) {
	if s == nil {
		return
	}
	inherited := hasEmit || s.child("defaults").has("emit")
	variants := s.objects("variants")
	if len(variants) == 0 && !inherited && !s.has("emit") {
		p.add(path, "emit is required when variants is empty")
	}
	for i, v := range variants {
		p.checkSpec(indexed(joinPath(path, "variants"), i)+".extract", v.child("extract"), inherited)
	}
	p.checkSpec(joinPath(path, "fallback"), s.child("fallback"), inherited)
}

// checkConditionGroup keeps an `all` or `any` group free of keys that only a single condition reads.
func checkConditionGroup(p *problems, path string, o *object) {
	if len(o.list("all"))+len(o.list("any")) == 0 {
		return
	}
	for _, k := range o.keys {
		if k != "all" && k != "any" && k != "not" {
			p.add(joinPath(path, k), "an all/any group cannot also set %s", k)
		}
	}
}

// checkStep reports an empty `case` on a findAll step, which the engine would read as no change of case.
func checkStep(p *problems, path string, o *object) {
	if o.text("mode") == "findAll" && o.has("case") && o.text("case") == "" {
		p.add(joinPath(path, "case"), "must be lower or upper")
	}
}
