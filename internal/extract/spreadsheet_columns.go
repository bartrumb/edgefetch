package extract

// usedSpreadsheetColumnsGo returns how many columns of a table to print. A published spreadsheet draws its whole grid:
// the header row is "", A, B, C ... and the columns after the data are blank in every row. Those are left out. Any other
// table keeps all its columns.
func usedSpreadsheetColumnsGo(rows [][]string) int {
	cols := 0
	for _, r := range rows {
		cols = max(cols, len(r))
	}
	if len(rows) < 2 || len(rows[0]) != cols || cols < 3 || rows[0][0] != "" || rows[0][1] != "A" || rows[0][2] != "B" {
		return cols
	}
	used := 1
	for _, r := range rows[1:] {
		for i := len(r) - 1; i >= used; i-- {
			if r[i] != "" {
				used = i + 1
				break
			}
		}
	}
	return max(used, 2)
}
