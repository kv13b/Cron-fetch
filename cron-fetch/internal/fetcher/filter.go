package fetcher

import (
	"slices"
	"strings"
	"unicode"
)

// FilterJobs keeps the jobs that match ANY of the roles AND ANY of the
// locations AND the experience range. An empty list, or a nil pair of
// experience bounds, means "no constraint" for that dimension.
//
// Roles are matched against the job title (see matchesRole).
// Locations are matched against the job's location (see matchesLocation).
// Experience is matched against what parseExperience found in the job's
// description, if the platform provided one — see matchesExperience.
func FilterJobs(jobs []Job, roles, locations []string, minExperience, maxExperience *int) []Job {
	matched := make([]Job, 0, len(jobs))
	for _, j := range jobs {
		if matchesAnyRole(j, roles) && matchesAnyLocation(j, locations) && matchesExperience(j, minExperience, maxExperience) {
			matched = append(matched, j)
		}
	}
	return matched
}

// matchesExperience reports whether a job's stated experience range (if any)
// overlaps the caller's desired [min, max] range. Either side of either
// range may be unbounded (nil). A job with no stated range always matches:
// excluding it on missing information could hide a genuinely relevant
// posting that simply didn't phrase its requirement in a recognized way.
func matchesExperience(j Job, min, max *int) bool {
	if min == nil && max == nil {
		return true
	}
	if j.expMin == nil && j.expMax == nil {
		return true
	}

	jobMin := 0
	if j.expMin != nil {
		jobMin = *j.expMin
	}
	if max != nil && jobMin > *max {
		return false
	}
	if min != nil && j.expMax != nil && *j.expMax < *min {
		return false
	}
	return true
}

func matchesAnyRole(j Job, roles []string) bool {
	if len(roles) == 0 {
		return true
	}
	for _, role := range roles {
		if matchesRole(j.Title, role) {
			return true
		}
	}
	return false
}

// matchesRole reports whether the title contains the role as written, or all
// its words in any order: "Backend Engineer" matches "Software Engineer
// (Backend)". Those must be whole words (or plurals), so that "AI Engineer"
// doesn't match "Maintenance Engineer".
func matchesRole(title, role string) bool {
	if strings.Contains(strings.ToLower(title), strings.ToLower(role)) {
		return true
	}
	titleWords, roleWords := words(title), words(role)
	for _, w := range roleWords {
		if !slices.Contains(titleWords, w) && !slices.Contains(titleWords, w+"s") {
			return false
		}
	}
	return len(roleWords) > 0
}

// sameWords writes job title words that have several spellings in one way.
var sameWords = strings.NewReplacer(
	" full stack ", " fullstack ",
	" back end ", " backend ",
	" front end ", " frontend ",
	" engr ", " engineer ",
)

// words splits a title into lower-case words. "+" and "#" are kept for C++ and C#.
func words(s string) []string {
	split := strings.FieldsFunc(strings.ToLower(s), func(r rune) bool {
		return !unicode.IsLetter(r) && !unicode.IsDigit(r) && r != '+' && r != '#'
	})
	return strings.Fields(sameWords.Replace(" " + strings.Join(split, " ") + " "))
}

func matchesAnyLocation(j Job, locations []string) bool {
	if len(locations) == 0 {
		return true
	}
	for _, loc := range locations {
		if matchesLocation(j, loc) {
			return true
		}
	}
	return false
}

// sameCity writes Bangalore's other name, and a common misspelling, one way.
var sameCity = strings.NewReplacer("bengaluru", "bangalore", "banglore", "bangalore")

// matchesLocation splits a filter like "Bangalore, India" into its
// comma-separated parts and requires every part to appear in the job's
// location. Whole-string matching would miss "Bangalore, Karnātaka, India",
// which is how the site actually writes it. "Remote" also counts if it
// appears in the title, since remote roles often aren't tagged in the
// location field.
func matchesLocation(j Job, filter string) bool {
	location := sameCity.Replace(strings.ToLower(j.Location))
	title := strings.ToLower(j.Title)

	hasPart := false
	for _, part := range strings.Split(sameCity.Replace(strings.ToLower(filter)), ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		hasPart = true
		if strings.Contains(location, part) {
			continue
		}
		if part == "remote" && strings.Contains(title, part) {
			continue
		}
		return false
	}
	return hasPart
}
