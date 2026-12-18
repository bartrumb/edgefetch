package politeness

// robotsMatch evaluates `/robots.txt` `*` wildcards and trailing `$` anchors in guaranteed O(P * T) time with zero
// heap allocations (`0 allocs/op` when no `*` wildcard splits are needed) and zero catastrophic regex backtracking risk.
func robotsMatch(pattern, target string) bool {
	c := compileRobotsRule(RobotsRule{Pattern: pattern})
	matched, _ := matchCompiledRobotsRule(&c, target)
	return matched
}
