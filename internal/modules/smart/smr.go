package smart

import (
	"regexp"
	"strings"
)

// smrModels are drive models known to use shingled magnetic recording
// (drive-managed SMR), from the vendors' own SMR lists (2020–2024). SMR
// disks stall writes for seconds while they rewrite shingles: the cause of
// the hang fbmon was built for.
var smrModels = []struct {
	re   *regexp.Regexp
	name string
}{
	{regexp.MustCompile(`^WDC? ?WD\d+EFAX`), "WD Red (EFAX)"},
	{regexp.MustCompile(`^WDC? ?WD\d+EZAZ`), "WD Blue (EZAZ)"},
	{regexp.MustCompile(`^WDC? ?WD\d+SPZX`), "WD Blue 2.5\" (SPZX)"},
	{regexp.MustCompile(`^WDC? ?WD\d+NPZZ`), "WD Blue 2.5\" (NPZZ)"},
	{regexp.MustCompile(`^ST\d+DM00[4-8]`), "Seagate Barracuda (DM004–DM008)"},
	{regexp.MustCompile(`^ST\d+AS000[12]`), "Seagate Archive"},
	{regexp.MustCompile(`^ST\d+LM0(15|24|48|49|00)`), "Seagate Barracuda 2.5\""},
	{regexp.MustCompile(`^(TOSHIBA )?HDWD2[46]0`), "Toshiba P300 4/6 TB"},
	{regexp.MustCompile(`^(TOSHIBA )?DT02ABA`), "Toshiba DT02"},
	{regexp.MustCompile(`^(TOSHIBA )?MQ04AB[FD]`), "Toshiba MQ04"},
	{regexp.MustCompile(`^(TOSHIBA )?HDWL1`), "Toshiba L200"},
}

// SMR says whether a disk records with SMR and why: the kernel reports a
// zoned device, smartctl's drive database names SMR in the family, or the
// model is on the known list.
func SMR(family, model, zoned string) (bool, string) {
	if z := strings.TrimSpace(zoned); z == "host-aware" || z == "host-managed" {
		return true, "zoned device (" + z + ")"
	}
	if strings.Contains(strings.ToUpper(family), "SMR") {
		return true, "drive database: " + family
	}
	m := strings.TrimSpace(model)
	for _, s := range smrModels {
		if s.re.MatchString(m) {
			return true, "known SMR model: " + s.name
		}
	}
	return false, ""
}
