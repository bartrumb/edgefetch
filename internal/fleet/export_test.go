package fleet

// ShardOrder deterministically rotates shards using FNV-1a(lower(trim(hint))).
// When hint is empty or len(shards) <= 1, a copy of shards in original order is returned.
func ShardOrder(hint string, shards []string) []string {
	return shardOrderWithSeq(hint, 0, false, shards)
}
