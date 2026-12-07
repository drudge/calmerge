package main

import (
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"
)

// outlookEasternVTZ is the VTIMEZONE Outlook publishes for an Eastern mailbox
// under its own name, "Customized Time Zone".
const outlookEasternVTZ = "BEGIN:VTIMEZONE\r\n" +
	"TZID:Customized Time Zone\r\n" +
	"BEGIN:STANDARD\r\n" +
	"DTSTART:16010101T020000\r\n" +
	"TZOFFSETFROM:-0400\r\n" +
	"TZOFFSETTO:-0500\r\n" +
	"RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=1SU;BYMONTH=11\r\n" +
	"END:STANDARD\r\n" +
	"BEGIN:DAYLIGHT\r\n" +
	"DTSTART:16010101T020000\r\n" +
	"TZOFFSETFROM:-0500\r\n" +
	"TZOFFSETTO:-0400\r\n" +
	"RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=2SU;BYMONTH=3\r\n" +
	"END:DAYLIGHT\r\n" +
	"END:VTIMEZONE\r\n"

// manitobaVTZ is a Windows zone name winToIANA doesn't list, defined by the
// feed with Central offsets.
const manitobaVTZ = "BEGIN:VTIMEZONE\r\n" +
	"TZID:Manitoba Standard Time\r\n" +
	"BEGIN:STANDARD\r\n" +
	"DTSTART:16010101T020000\r\n" +
	"TZOFFSETFROM:-0500\r\n" +
	"TZOFFSETTO:-0600\r\n" +
	"RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=1SU;BYMONTH=11\r\n" +
	"END:STANDARD\r\n" +
	"BEGIN:DAYLIGHT\r\n" +
	"DTSTART:16010101T020000\r\n" +
	"TZOFFSETFROM:-0600\r\n" +
	"TZOFFSETTO:-0500\r\n" +
	"RRULE:FREQ=YEARLY;INTERVAL=1;BYDAY=2SU;BYMONTH=3\r\n" +
	"END:DAYLIGHT\r\n" +
	"END:VTIMEZONE\r\n"

// TestResolveFeedTZ: TZIDs gocal can't load become IANA zones it can, from
// the feed's own VTIMEZONE when there is one, and nothing else changes.
func TestResolveFeedTZ(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Date(2026, 12, 7, 10, 0, 0, 0, ny)
	tests := []struct{ name, in, want string }{
		{"custom zone from its VTIMEZONE",
			outlookEasternVTZ + "DTSTART;TZID=Customized Time Zone:20261207T093000\r\n",
			"DTSTART;TZID=America/New_York:20261207T093000\r\n"},
		{"unlisted Windows name from its VTIMEZONE",
			manitobaVTZ + "DTSTART;TZID=Manitoba Standard Time:20261207T100000\r\n",
			"DTSTART;TZID=America/Chicago:20261207T100000\r\n"},
		{"no VTIMEZONE falls back to the configured zone",
			"DTSTART;TZID=Mystery Zone:20261207T140000\r\n",
			"DTSTART;TZID=America/New_York:20261207T140000\r\n"},
		{"quoted Windows name",
			"DTSTART;TZID=\"Eastern Standard Time\":20261207T160000\r\n",
			"DTSTART;TZID=America/New_York:20261207T160000\r\n"},
		{"quoted IANA name",
			"DTSTART;TZID=\"America/Chicago\":20261207T160000\r\n",
			"DTSTART;TZID=America/Chicago:20261207T160000\r\n"},
		{"folded TZID value",
			outlookEasternVTZ + "EXDATE;TZID=Customized \r\n Time Zone:20261207T093000\r\n",
			"EXDATE;TZID=America/New_York:20261207T093000\r\n"},
		{"loadable zones and UTC times untouched",
			"DTSTART;TZID=America/Chicago:20261207T100000\r\nDTEND:20261207T160000Z\r\n",
			"DTSTART;TZID=America/Chicago:20261207T100000\r\nDTEND:20261207T160000Z\r\n"},
		{"Outlook's own X- TZID property untouched",
			"X-MICROSOFT-CDO-TZID:11\r\n",
			"X-MICROSOFT-CDO-TZID:11\r\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := resolveFeedTZ(tt.in, ny, now)
			// VTIMEZONE blocks get rewritten too; only what follows them is
			// checked here.
			const end = "END:VTIMEZONE\r\n"
			if i := strings.LastIndex(got, end); i >= 0 {
				got = got[i+len(end):]
			}
			if got != tt.want {
				t.Errorf("resolveFeedTZ = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestMatchZone: a VTIMEZONE matches the zone with the same winter and summer
// offsets, the configured zone first.
func TestMatchZone(t *testing.T) {
	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	tests := []struct {
		name string
		d    vtzOffsets
		want string
	}{
		{"Outlook custom Eastern", parseVTimezones(outlookEasternVTZ)["Customized Time Zone"], "America/New_York"},
		{"Manitoba", parseVTimezones(manitobaVTZ)["Manitoba Standard Time"], "America/Chicago"},
		{"standard part only", vtzOffsets{std: 5*3600 + 30*60, hasStd: true}, "Asia/Kolkata"},
		{"no offsets", vtzOffsets{}, ""},
	}
	for _, tt := range tests {
		if got := matchZone(tt.d, ny, 2026); got != tt.want {
			t.Errorf("%s: matchZone = %q, want %q", tt.name, got, tt.want)
		}
	}
}

func TestParseUTCOffset(t *testing.T) {
	tests := []struct {
		in   string
		want int
		ok   bool
	}{
		{"-0500", -5 * 3600, true},
		{"+0530", 5*3600 + 30*60, true},
		{"+0000", 0, true},
		{"-034500", -(3*3600 + 45*60), true},
		{"0500", 0, false},
		{"+-500", 0, false},
		{"", 0, false},
	}
	for _, tt := range tests {
		got, ok := parseUTCOffset(tt.in)
		if got != tt.want || ok != tt.ok {
			t.Errorf("parseUTCOffset(%q) = %d, %v; want %d, %v", tt.in, got, ok, tt.want, tt.ok)
		}
	}
}

// TestFetchFeedCustomizedTimeZone: an Outlook feed whose events use
// TZID=Customized Time Zone (and an unlisted Windows name) comes out at the
// right Eastern times instead of five hours early.
func TestFetchFeedCustomizedTimeZone(t *testing.T) {
	const ics = "BEGIN:VCALENDAR\r\n" +
		"VERSION:2.0\r\n" +
		"PRODID:Microsoft Exchange Server 2010\r\n" +
		outlookEasternVTZ +
		manitobaVTZ +
		"BEGIN:VEVENT\r\n" +
		"UID:custom-1@example.com\r\n" +
		"SUMMARY:Stand up\r\n" +
		"DTSTART;TZID=Customized Time Zone:20261207T093000\r\n" +
		"DTEND;TZID=Customized Time Zone:20261207T094500\r\n" +
		"DTSTAMP:20261207T120000Z\r\n" +
		"END:VEVENT\r\n" +
		"BEGIN:VEVENT\r\n" +
		"UID:manitoba-1@example.com\r\n" +
		"SUMMARY:Winnipeg sync\r\n" +
		"DTSTART;TZID=Manitoba Standard Time:20261207T100000\r\n" +
		"DTEND;TZID=Manitoba Standard Time:20261207T103000\r\n" +
		"DTSTAMP:20261207T120000Z\r\n" +
		"END:VEVENT\r\n" +
		"BEGIN:VEVENT\r\n" +
		"UID:mystery-1@example.com\r\n" +
		"SUMMARY:Undefined zone\r\n" +
		"DTSTART;TZID=Mystery Zone:20261207T140000\r\n" +
		"DTEND;TZID=Mystery Zone:20261207T150000\r\n" +
		"DTSTAMP:20261207T120000Z\r\n" +
		"END:VEVENT\r\n" +
		"END:VCALENDAR\r\n"

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/calendar")
		_, _ = w.Write([]byte(ics))
	}))
	defer srv.Close()

	ny, err := time.LoadLocation("America/New_York")
	if err != nil {
		t.Fatal(err)
	}
	start := time.Date(2026, 12, 7, 0, 0, 0, 0, ny)
	evs, err := fetchFeed(srv.Client(), Feed{Name: "Work", URL: srv.URL}, start, start.AddDate(0, 0, 1), ny, start, feedOptions{})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range evs {
		got[e.Name] = e.Start
	}
	want := map[string]string{
		"Stand up":       "2026-12-07T09:30:00-05:00",
		"Winnipeg sync":  "2026-12-07T11:00:00-05:00",
		"Undefined zone": "2026-12-07T14:00:00-05:00",
	}
	if !reflect.DeepEqual(got, want) {
		t.Errorf("starts = %q, want %q", got, want)
	}
}
