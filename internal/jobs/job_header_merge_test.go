package jobs

import "testing"

func TestMissingJobPostingHeaderMarkdown(t *testing.T) {
	jp := StructuredJobPosting{
		Title: "Vice President", HiringOrganization: "Example Bank", JobLocation: []string{"New York, New York, USA"},
		EmploymentType: "FULL_TIME", DatePosted: "2026-11-28", ApplyURL: "https://jobs.example.com/job/1",
	}
	full := FormatJobPostingHeaderMarkdown(jp)
	for _, tc := range []struct{ name, markdown, want string }{
		{"no page text", "", full},
		{"page without facts", "# Vice President\n\nLead the team.", full},
		{"adapter printed every fact but no pay", "# Vice President\n\n- **Company**: Example Bank\n- **Location**: New York, New York, USA\n- **Employment Type**: FULL_TIME\n- **Posted**: 2026-11-28\n- **Closes**: 2026-12-28\n- **URL**: https://jobs.example.com/job/1\n\n## Description", ""},
		{"adapter printed some facts", "# Vice President\n\n- **Company**: Example Bank\n- **URL**: https://jobs.example.com/job/1\n", "- **Location**: New York, New York, USA\n- **Employment Type**: FULL_TIME\n- **Posted**: 2026-11-28"},
	} {
		if got := MissingJobPostingHeaderMarkdown(jp, tc.markdown); got != tc.want {
			t.Errorf("%s: got %q, want %q", tc.name, got, tc.want)
		}
	}
}
