package main

import (
	"log"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/apognu/gocal/parser"
)

// tzidRE matches a TZID: the VTIMEZONE property at the start of a line
// (TZID:...) or a property parameter (;TZID=...). The value runs to the next
// ':' or ';' and may span folded continuation lines.
var tzidRE = regexp.MustCompile(`(?im)(^TZID:|;TZID=)((?:[^:;\r\n]|\r?\n[ \t])+)`)

// vtzOffsets is what a feed's VTIMEZONE block says about a zone: the UTC
// offsets (seconds east) of its standard and daylight parts.
type vtzOffsets struct {
	std, dst       int
	hasStd, hasDst bool
}

// zoneCandidates are the IANA zones a custom VTIMEZONE can be matched to:
// every zone winToIANA knows, sorted so the pick is stable.
var zoneCandidates = func() []string {
	seen := map[string]bool{}
	var out []string
	for _, iana := range winToIANA {
		if !seen[iana] {
			seen[iana] = true
			out = append(out, iana)
		}
	}
	sort.Strings(out)
	return out
}()

// loggedTZ remembers which TZID resolutions have been logged, so each shows
// up once per process instead of on every refresh.
var loggedTZ sync.Map

// resolveFeedTZ rewrites every TZID gocal can't load to an IANA zone it can.
// Outlook publishes most events with TZID=Customized Time Zone, plus the odd
// Windows name winToIANA doesn't list (Manitoba, Paraguay). gocal reads those
// times as UTC, so a 9:30 Eastern meeting came out at 4:30. Each such TZID
// becomes, in order: itself without quotes, if that loads; its winToIANA
// entry; the zone matching the feed's own VTIMEZONE definition of it; or the
// configured zone. Runs after remapWindowsTZ, so known unquoted Windows names
// are IANA by now. Line folding is left alone because gocal reads lines with
// a bufio.Scanner and its 64KB line cap.
func resolveFeedTZ(ics string, loc *time.Location, now time.Time) string {
	var defs map[string]vtzOffsets
	resolved := map[string]string{}
	return tzidRE.ReplaceAllStringFunc(ics, func(m string) string {
		sub := tzidRE.FindStringSubmatch(m)
		raw := strings.TrimSpace(foldRE.ReplaceAllString(sub[2], ""))
		if gocalLoads(raw) {
			return m
		}
		id := strings.Trim(raw, `"`)
		name, ok := resolved[id]
		if !ok {
			how := ""
			switch iana, mapped := winToIANA[id]; {
			case gocalLoads(id):
				name = id
			case mapped:
				name = iana
			default:
				if defs == nil {
					defs = parseVTimezones(foldRE.ReplaceAllString(ics, ""))
				}
				if d, found := defs[id]; found {
					name = matchZone(d, loc, now.Year())
				}
				how = "its VTIMEZONE offsets"
				if name == "" {
					name, how = loc.String(), "the configured zone (no usable VTIMEZONE)"
				}
			}
			resolved[id] = name
			if how != "" {
				if _, seen := loggedTZ.LoadOrStore(id+"\x00"+name, true); !seen {
					log.Printf("feed TZID %q isn't a zone Go knows; reading it as %s, from %s", id, name, how)
				}
			}
		}
		return sub[1] + name
	})
}

// gocalLoads reports whether gocal resolves tzid by itself, using the same
// lookup it does.
func gocalLoads(tzid string) bool {
	_, err := parser.LoadTimezone(tzid)
	return err == nil
}

// parseVTimezones reads the VTIMEZONE blocks of an unfolded feed, keyed by
// TZID. When a block has several STANDARD or DAYLIGHT parts (older rules
// first), the last one wins.
func parseVTimezones(unfolded string) map[string]vtzOffsets {
	defs := map[string]vtzOffsets{}
	var (
		id, part string
		cur      vtzOffsets
		in       bool
	)
	for _, line := range strings.Split(unfolded, "\n") {
		key, val, ok := strings.Cut(strings.TrimRight(line, "\r"), ":")
		if !ok {
			continue
		}
		key = strings.ToUpper(strings.TrimSpace(key))
		switch {
		case key == "BEGIN" && strings.EqualFold(val, "VTIMEZONE"):
			in, id, part, cur = true, "", "", vtzOffsets{}
		case !in:
		case key == "END" && strings.EqualFold(val, "VTIMEZONE"):
			if id != "" {
				defs[id] = cur
			}
			in = false
		case key == "BEGIN":
			part = strings.ToUpper(strings.TrimSpace(val))
		case key == "END":
			part = ""
		case key == "TZID" && part == "":
			id = strings.Trim(strings.TrimSpace(val), `"`)
		case key == "TZOFFSETTO":
			if off, ok := parseUTCOffset(val); ok {
				switch part {
				case "STANDARD":
					cur.std, cur.hasStd = off, true
				case "DAYLIGHT":
					cur.dst, cur.hasDst = off, true
				}
			}
		}
	}
	return defs
}

// parseUTCOffset parses an iCalendar UTC offset (+HHMM or +HHMMSS) into
// seconds east of UTC.
func parseUTCOffset(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if len(s) != 5 && len(s) != 7 || (s[0] != '+' && s[0] != '-') {
		return 0, false
	}
	for _, c := range s[1:] {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.Atoi(s[1:])
	if err != nil {
		return 0, false
	}
	if len(s) == 5 {
		n *= 100
	}
	secs := n/10000*3600 + n/100%100*60 + n%100
	if s[0] == '-' {
		secs = -secs
	}
	return secs, true
}

// matchZone finds the IANA zone whose offsets in mid-January and mid-July of
// year match a VTIMEZONE definition. The configured zone is tried first, so
// an Eastern custom zone becomes America/New_York rather than some other zone
// that shares its offsets. It returns "" when nothing matches.
func matchZone(d vtzOffsets, loc *time.Location, year int) string {
	if !d.hasStd && !d.hasDst {
		return ""
	}
	a, b := d.std, d.dst
	if !d.hasStd {
		a = d.dst
	}
	if !d.hasDst {
		b = a
	}
	for _, name := range append([]string{loc.String()}, zoneCandidates...) {
		z, err := time.LoadLocation(name)
		if err != nil {
			continue
		}
		_, jan := time.Date(year, time.January, 15, 12, 0, 0, 0, z).Zone()
		_, jul := time.Date(year, time.July, 15, 12, 0, 0, 0, z).Zone()
		if (jan == a && jul == b) || (jan == b && jul == a) {
			return name
		}
	}
	return ""
}
