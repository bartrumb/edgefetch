//go:build !race

package dsl

const (
	dslRaceEnabled  = false
	dslRaceBudgetMs = 50
)
