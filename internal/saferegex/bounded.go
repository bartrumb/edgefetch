package saferegex

// checker counts in how many ways a text can be split between the variable parts of a pattern.
type checker struct {
	f       flags
	forever int // unbounded repeats that nothing ends
}

func isBounded(branches [][]item, f flags) bool {
	c := checker{f: f}
	for _, br := range branches {
		if _, ok := c.sequence(br, len(branches) == 1, true); !ok {
			return false
		}
	}
	return true
}

// flatten unwraps plain groups, so `(a{0,32})(a{0,32})` is checked like `a{0,32}a{0,32}`.
func flatten(items []item) []item {
	var out []item
	for _, it := range items {
		if it.kind == group && len(it.branches) == 1 && it.min == 1 && it.max == 1 {
			out = append(out, flatten(it.branches[0])...)
		} else {
			out = append(out, it)
		}
	}
	return out
}

// sequence checks one alternative and returns its number of paths. atEnd means that nothing follows it.
func (c *checker) sequence(raw []item, top, atEnd bool) (paths int, ok bool) {
	items := flatten(raw)
	anchored := top && !c.f.multiline && len(items) > 0 && items[0].kind == anchor && items[0].caret
	var (
		open     charset // what the variable parts since the last barrier can match
		variable int     // how many variable parts there are since then
		running  bool    // an unbounded repeat is among them
		literals int     // required literal characters since the last unbounded repeat
	)
	paths = 1
	reset := func() { open, variable, running, paths = charset{}, 0, false, 1 }
	startRun := func() { running, literals = true, 0 }
	grow := func(factor int, set charset) bool {
		paths *= factor
		variable++
		open = open.or(set)
		return paths <= maxPaths
	}
	for i, it := range items {
		if it.kind == anchor {
			continue
		}

		// A required character that the variable part before it cannot match ends that part: `[^/]+/`.
		if variable == 1 && it.minLen >= 1 && it.first.disjoint(open) {
			reset()
		}

		if it.kind == group && len(it.branches) == 1 && it.min == 0 && it.max == 1 {
			inner := flatten(it.branches[0])
			if variable <= 1 && startsWithBarrier(inner, open) && barrierFollows(items[i+1:], open, it.all, atEnd) {
				reset()
			}
			sub, ok := c.sequence(inner, false, i == len(items)-1 && atEnd)
			if !ok {
				return 0, false
			}
			if it.hasForever {
				if running {
					return 0, false
				}
				startRun()
			}
			if !grow(max(2, sub+1), it.all) {
				return 0, false
			}
			continue
		}

		innerPaths, choices := 1, 1
		if it.kind == group {
			if innerPaths, choices, ok = c.alternatives(it.branches); !ok {
				return 0, false
			}
			if len(it.branches) > 1 && it.hasForever && it.max != unbounded {
				if running {
					return 0, false
				}
				startRun()
			}
		}

		switch {
		case it.min < it.max:
			repeats := it.max - it.min + 1
			if it.max == unbounded {
				repeats = 32
				if running {
					// A second wildcard is fine when the text between the two is fixed: `^/blog/.*/comments/.*$`.
					c.forever++
					last := i == len(items)-1 && atEnd
					if c.forever > 2 || literals < 2 || !anchored && !last {
						return 0, false
					}
					paths = 1
				} else if c.forever == 0 {
					c.forever = 1
				}
				startRun()
			}
			if !grow(repeats*choices*innerPaths, it.all) {
				return 0, false
			}
		case choices*innerPaths > 1:
			for range it.min {
				if paths *= choices * innerPaths; paths > maxPaths {
					return 0, false
				}
			}
			variable++
			open = open.or(it.all)
		default:
			if it.literal {
				literals += it.min
			}
			if variable > 0 {
				open = open.or(it.all)
			}
		}
	}
	return paths, true
}

func startsWithBarrier(items []item, open charset) bool {
	for _, it := range items {
		if it.kind != anchor {
			return it.minLen >= 1 && it.first.disjoint(open)
		}
	}
	return false
}

func barrierFollows(rest []item, open, inner charset, atEnd bool) bool {
	for _, it := range rest {
		if it.kind != anchor {
			return it.minLen >= 1 && it.first.disjoint(open) && it.first.disjoint(inner)
		}
	}
	return atEnd
}

// alternatives checks the branches of a group. choices is 1 when the first character settles which branch matches and
// all branches have the same length.
func (c *checker) alternatives(branches [][]item) (paths, choices int, ok bool) {
	paths, choices = 1, len(branches)
	settled, length := len(branches) > 1, 0
	var first charset
	for _, br := range branches {
		sub, ok := c.sequence(br, false, false)
		if !ok {
			return 0, 0, false
		}
		paths = max(paths, sub)
		sum := summarize(br)
		switch {
		case sum.minLen < 1 || sum.minLen != sum.maxLen || !sum.first.disjoint(first):
			settled = false
		case length == 0:
			length = sum.minLen
		case length != sum.minLen:
			settled = false
		}
		first = first.or(sum.first)
	}
	if settled {
		choices = 1
	}
	return paths, choices, true
}
