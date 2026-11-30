package releasechecks

import (
	"fmt"
	"sort"
	"strings"

	"taosync/internal/trustmanifest"
)

// VerifyRows checks that a published manifest carries exactly the builds that
// were really produced: the same set of version/arch/sha256 rows, with no row
// missing and no extra row. It is the check the client updater implicitly
// trusts, so a published latest.json must be compared against the digests
// computed from the archives rather than merely parsed.
func VerifyRows(label string, published, expected []trustmanifest.Build) error {
	key := func(row trustmanifest.Build) string {
		return row.Version + "/" + row.Arch + "/" + row.SHA256
	}
	wanted := map[string]bool{}
	byVersionArch := map[string][]string{}
	for _, row := range expected {
		wanted[key(row)] = true
		byVersionArch[row.Version+"/"+row.Arch] = append(byVersionArch[row.Version+"/"+row.Arch], row.SHA256)
	}
	seen := map[string]bool{}
	problems := []string{}
	for _, row := range published {
		identity := key(row)
		if wanted[identity] {
			seen[identity] = true
			continue
		}
		// Distinguish a wrong digest from a row that should not exist at all, so
		// the failure names the actual break.
		if digests, ok := byVersionArch[row.Version+"/"+row.Arch]; ok {
			problems = append(problems, fmt.Sprintf("%s/%s has sha256 %s, expected %s",
				row.Version, row.Arch, row.SHA256, strings.Join(digests, " or ")))
			continue
		}
		problems = append(problems, fmt.Sprintf("%s/%s is not a built artifact", row.Version, row.Arch))
	}
	missing := []string{}
	for identity := range wanted {
		if !seen[identity] {
			missing = append(missing, identity)
		}
	}
	sort.Strings(missing)
	for _, identity := range missing {
		problems = append(problems, identity+" is missing")
	}
	if len(problems) == 0 {
		return nil
	}
	sort.Strings(problems)
	return fmt.Errorf("%s does not match the built artifacts: %s", label, strings.Join(problems, "; "))
}
