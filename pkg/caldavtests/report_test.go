// Vikunja is a to-do list application to facilitate your life.
// Copyright 2018-present Vikunja and contributors. All rights reserved.
//
// This program is free software: you can redistribute it and/or modify
// it under the terms of the GNU Affero General Public License as published by
// the Free Software Foundation, either version 3 of the License, or
// (at your option) any later version.
//
// This program is distributed in the hope that it will be useful,
// but WITHOUT ANY WARRANTY; without even the implied warranty of
// MERCHANTABILITY or FITNESS FOR A PARTICULAR PURPOSE.  See the
// GNU Affero General Public License for more details.
//
// You should have received a copy of the GNU Affero General Public License
// along with this program.  If not, see <https://www.gnu.org/licenses/>.

package caldavtests

import (
	"encoding/xml"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"

	ics "github.com/arran4/golang-ical"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"xorm.io/builder"
)

func TestReportCalendarQuery(t *testing.T) {
	// RFC 4791 §7.8 (rfc4791.txt line 1967):
	// "The CALDAV:calendar-query REPORT performs a search for all calendar
	//  object resources that match a specified filter."

	t.Run("calendar-query responses include valid calendar-data", func(t *testing.T) {
		e := setupTestEnv(t)

		rec := caldavREPORT(t, e, "/dav/projects/36", ReportCalendarQuery)

		ms := parseMultistatus(t, rec)
		for i, r := range ms.Responses {
			prop := getSuccessfulProp(t, r)
			assert.NotEmpty(t, prop.CalendarData,
				"Response %d should include calendar-data. Href: %s", i, r.Href)

			// Each calendar-data should be parseable iCalendar
			cal := parseICalFromString(t, prop.CalendarData)
			vtodo := getVTodo(t, cal)

			uid := getVTodoProperty(vtodo, ics.ComponentPropertyUniqueId)
			assert.NotEmpty(t, uid, "VTODO %d should have a UID", i)

			summary := getVTodoProperty(vtodo, ics.ComponentPropertySummary)
			assert.NotEmpty(t, summary, "VTODO %d should have a SUMMARY", i)
		}
	})

	t.Run("calendar-query on nonexistent project returns error", func(t *testing.T) {
		e := setupTestEnv(t)

		rec := caldavREPORT(t, e, "/dav/projects/99999", ReportCalendarQuery)

		// Should be 404 or similar error, not 200/207
		assert.NotEqual(t, 207, rec.Code,
			"REPORT on nonexistent project should not return 207")
	})

	t.Run("calendar-query on project 38 returns correct task count", func(t *testing.T) {
		e := setupTestEnv(t)

		rec := caldavREPORT(t, e, "/dav/projects/38", ReportCalendarQuery)

		assertResponseStatus(t, rec, 207)
		ms := parseMultistatus(t, rec)
		// Project 38 has 2 tasks (44, 46)
		assert.Len(t, ms.Responses, 2,
			"Project 38 should have 2 tasks")
	})

	// Percent signs used to be corrupted with Go fmt verb artifacts like
	// %!s(MISSING), but only in REPORT responses (#3230).
	t.Run("calendar-query preserves percent signs in task data", func(t *testing.T) {
		e := setupTestEnv(t)

		vtodo := NewVTodo("percent-uid", "Test %s and %d verbs, 100% done").Build()
		rec := caldavPUT(t, e, "/dav/projects/36/percent-uid.ics", vtodo)
		assertResponseStatus(t, rec, 201)

		rec = caldavREPORT(t, e, "/dav/projects/36", ReportCalendarQuery)
		assertResponseStatus(t, rec, 207)

		body := rec.Body.String()
		assert.Contains(t, body, `Test %s and %d verbs\, 100% done`)
		assert.NotContains(t, body, "(MISSING)")
		assert.NotContains(t, body, "(NOVERB)")
	})
}

func TestReportCalendarMultiget(t *testing.T) {
	// RFC 4791 §7.9 (rfc4791.txt line 3479):
	// "The CALDAV:calendar-multiget REPORT is used to retrieve specific
	//  calendar object resources from within a collection."

	t.Run("calendar-multiget returns requested tasks", func(t *testing.T) {
		e := setupTestEnv(t)

		// Request two specific tasks from project 36
		body := ReportCalendarMultiget(
			"/dav/projects/36/uid-caldav-test.ics",
			"/dav/projects/36/uid-caldav-test-parent-task.ics",
		)

		rec := caldavREPORT(t, e, "/dav/projects/36", body)

		assertResponseStatus(t, rec, 207)
		ms := parseMultistatus(t, rec)

		assert.Len(t, ms.Responses, 2,
			"Should return exactly the 2 requested tasks")
	})

	t.Run("calendar-multiget returns calendar-data for each task", func(t *testing.T) {
		e := setupTestEnv(t)

		body := ReportCalendarMultiget(
			"/dav/projects/36/uid-caldav-test.ics",
		)

		rec := caldavREPORT(t, e, "/dav/projects/36", body)

		assertResponseStatus(t, rec, 207)
		ms := parseMultistatus(t, rec)
		require.Len(t, ms.Responses, 1)

		prop := getSuccessfulProp(t, ms.Responses[0])
		assert.NotEmpty(t, prop.CalendarData, "Should include calendar-data")
		assert.NotEmpty(t, prop.GetETag, "Should include ETag")

		// Verify the returned data matches the requested task
		cal := parseICalFromString(t, prop.CalendarData)
		vtodo := getVTodo(t, cal)
		assert.Equal(t, "uid-caldav-test", getVTodoProperty(vtodo, ics.ComponentPropertyUniqueId))
	})

	t.Run("calendar-multiget with empty href list returns empty", func(t *testing.T) {
		e := setupTestEnv(t)

		body := ReportCalendarMultiget() // No hrefs

		rec := caldavREPORT(t, e, "/dav/projects/36", body)

		// Should return 207 with no responses, or possibly an error
		assert.True(t, rec.Code == 207 || rec.Code >= 400,
			"Empty multiget should return 207 (empty) or an error, got %d", rec.Code)
	})

	t.Run("calendar-multiget ETags match PROPFIND ETags", func(t *testing.T) {
		e := setupTestEnv(t)

		// Get ETag via PROPFIND
		propfindRec := caldavPROPFIND(t, e, "/dav/projects/36/uid-caldav-test.ics", "0", PropfindResourceProperties)
		assertResponseStatus(t, propfindRec, 207)
		propfindMs := parseMultistatus(t, propfindRec)
		propfindEtag := getSuccessfulProp(t, propfindMs.Responses[0]).GetETag

		// Get ETag via multiget REPORT
		body := ReportCalendarMultiget("/dav/projects/36/uid-caldav-test.ics")
		reportRec := caldavREPORT(t, e, "/dav/projects/36", body)
		assertResponseStatus(t, reportRec, 207)
		reportMs := parseMultistatus(t, reportRec)
		reportEtag := getSuccessfulProp(t, reportMs.Responses[0]).GetETag

		// ETags should match between PROPFIND and REPORT
		assert.Equal(t, propfindEtag, reportEtag,
			"ETag from PROPFIND and calendar-multiget should match")
	})
}

func calendarQueryWithTodoFilter(todoFilter string) string {
	return `<?xml version="1.0" encoding="utf-8" ?>
<C:calendar-query xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:D="DAV:">
  <D:prop>
    <D:getetag/>
  </D:prop>
  <C:filter>
    <C:comp-filter name="VCALENDAR">
      <C:comp-filter name="VTODO">` + todoFilter + `</C:comp-filter>
    </C:comp-filter>
  </C:filter>
</C:calendar-query>`
}

func etagOnly(hrefs ...string) []expectedDAVResponse {
	out := make([]expectedDAVResponse, 0, len(hrefs))
	for _, href := range hrefs {
		out = append(out, expectedDAVResponse{
			href: href,
			ok:   map[xml.Name]string{davName("getetag"): anyValue},
		})
	}
	return out
}

func project36TaskHrefs() []string {
	hrefs := make([]string, 0, len(project36TaskTitles))
	for href := range project36TaskTitles {
		hrefs = append(hrefs, href)
	}
	return hrefs
}

func TestReportCalendarMultigetMissingAndForeignHrefs(t *testing.T) {
	e := setupTestEnv(t)
	const missing = "/dav/projects/36/nonexistent-uid.ics"
	// Exists and is readable, but lives outside the requested collection (GHSA-48ch-p4gq-x46x).
	const outside = "/dav/projects/38/uid-caldav-test-child-task-2.ics"

	rec := caldavREPORT(t, e, "/dav/projects/36", ReportCalendarMultiget(taskHref, missing, outside))

	require.Equal(t, 207, rec.Code, "Body:\n%s", rec.Body.String())
	assertDAVResponses(t, rec, []expectedDAVResponse{
		{
			href: taskHref,
			ok: map[xml.Name]string{
				davName("getetag"):       anyValue,
				calName("calendar-data"): anyValue,
			},
		},
		{
			href:   missing,
			status: http.StatusNotFound,
		},
		{
			href:   outside,
			status: http.StatusNotFound,
		},
	})
}

func TestReportUnknownType(t *testing.T) {
	e := setupTestEnv(t)

	rec := caldavREPORT(t, e, "/dav/projects/36", `<?xml version="1.0" encoding="utf-8" ?>
<C:free-busy-query xmlns:C="urn:ietf:params:xml:ns:caldav">
  <C:time-range start="20060104T140000Z" end="20060105T220000Z"/>
</C:free-busy-query>`)

	// RFC 3253 §3.6
	assertDAVError(t, rec, davName("supported-report"))
}

func TestReportCalendarQueryFilters(t *testing.T) {
	tests := []struct {
		name   string
		filter string
		hrefs  []string
	}{
		{
			name:  "VTODO comp-filter only",
			hrefs: project36TaskHrefs(),
		},
		{
			// Every fixture task is due 2023-03-01 15:00 UTC.
			name:   "time-range after the due dates",
			filter: `<C:time-range start="20300101T000000Z" end="20300102T000000Z"/>`,
		},
		{
			name:   "time-range around the due dates",
			filter: `<C:time-range start="20230301T000000Z" end="20230302T000000Z"/>`,
			hrefs:  project36TaskHrefs(),
		},
		{
			name:   "prop-filter text-match",
			filter: `<C:prop-filter name="SUMMARY"><C:text-match collation="i;ascii-casemap">Child</C:text-match></C:prop-filter>`,
			hrefs:  []string{"/dav/projects/36/uid-caldav-test-child-task.ics"},
		},
		{
			name:   "prop-filter text-match is case-insensitive",
			filter: `<C:prop-filter name="SUMMARY"><C:text-match collation="i;ascii-casemap">child TASK</C:text-match></C:prop-filter>`,
			hrefs:  []string{"/dav/projects/36/uid-caldav-test-child-task.ics"},
		},
		{
			name:   "prop-filter text-match without hits",
			filter: `<C:prop-filter name="SUMMARY"><C:text-match collation="i;ascii-casemap">no such summary</C:text-match></C:prop-filter>`,
		},
	}

	e := setupTestEnv(t)
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := caldavREPORT(t, e, "/dav/projects/36", calendarQueryWithTodoFilter(tc.filter))

			require.Equal(t, 207, rec.Code, "Body:\n%s", rec.Body.String())
			assertDAVResponses(t, rec, etagOnly(tc.hrefs...))
		})
	}
}

func TestReportMalformedBody(t *testing.T) {
	e := setupTestEnv(t)

	for name, tc := range map[string]struct {
		body   string
		status int
	}{
		"empty": {
			body:   "",
			status: http.StatusBadRequest,
		},
		"not XML": {
			body:   "<<<",
			status: http.StatusBadRequest,
		},
		"truncated": {
			body:   `<C:calendar-query xmlns:C="urn:ietf:params:xml:ns:caldav">`,
			status: http.StatusBadRequest,
		},
		"calendar-query without a filter": {
			body: `<C:calendar-query xmlns:C="urn:ietf:params:xml:ns:caldav" xmlns:D="DAV:">
  <D:prop><D:getetag/></D:prop>
</C:calendar-query>`,
			status: http.StatusBadRequest,
		},
		"oversized": {
			body:   strings.Repeat("a", 1<<20+1),
			status: http.StatusRequestEntityTooLarge,
		},
	} {
		t.Run(name, func(t *testing.T) {
			rec := caldavREPORT(t, e, "/dav/projects/36", tc.body)
			assert.Equal(t, tc.status, rec.Code, "Body:\n%s", rec.Body.String())
		})
	}
}

// The access decision comes before the body: a bad body must not tell an unreadable
// target from a missing one, and neither of them reads it at all.
func TestReportDecidesAccessBeforeReadingTheBody(t *testing.T) {
	bodies := map[string]func() io.Reader{
		"malformed body": func() io.Reader { return strings.NewReader("this is not xml") },
		"oversized body": func() io.Reader {
			return strings.NewReader(ReportCalendarQuery + strings.Repeat(" ", 1<<20))
		},
		"unreadable body": func() io.Reader { return errReader{} },
	}
	targets := []struct {
		name string
		path string
		// per body; nil means 404 for every one
		want map[string]int
	}{
		{
			name: "unreadable collection",
			path: "/dav/projects/1",
		},
		{
			name: "unreadable object",
			path: "/dav/projects/1/uid-caldav-test.ics",
		},
		{
			name: "missing collection",
			path: "/dav/projects/99999",
		},
		{
			name: "missing object",
			path: "/dav/projects/36/does-not-exist.ics",
		},
		{
			name: "readable collection",
			path: "/dav/projects/36",
			want: map[string]int{
				"malformed body":  http.StatusBadRequest,
				"oversized body":  http.StatusRequestEntityTooLarge,
				"unreadable body": http.StatusBadRequest,
			},
		},
	}

	e := setupTestEnv(t)
	for _, target := range targets {
		for name, body := range bodies {
			t.Run(target.name+" "+name, func(t *testing.T) {
				req := httptest.NewRequest("REPORT", target.path, body())
				req.Header.Set("Authorization", basicAuthHeader(testuser15.Username, fixturePassword))
				rec := httptest.NewRecorder()
				e.ServeHTTP(rec, req)

				want := http.StatusNotFound
				if target.want != nil {
					want = target.want[name]
				}
				assert.Equal(t, want, rec.Code, "Body:\n%s", rec.Body.String())
			})
		}
	}
}

const reportFreeBusy = `<?xml version="1.0" encoding="utf-8" ?>
<C:free-busy-query xmlns:C="urn:ietf:params:xml:ns:caldav">
  <C:time-range start="20060104T140000Z" end="20060105T220000Z"/>
</C:free-busy-query>`

func TestReportTargets(t *testing.T) {
	e := setupTestEnv(t)

	// They hold no calendar data, so they take no REPORT at all, whatever the body.
	for _, tc := range []struct {
		name, path, allow string
	}{
		{
			name:  "entry",
			path:  "/dav/",
			allow: allowEntry,
		},
		{
			name:  "principal",
			path:  user15Principal,
			allow: allowEntry,
		},
		{
			name:  "well-known",
			path:  "/.well-known/caldav",
			allow: allowEntry,
		},
		{
			name:  "home set",
			path:  "/dav/projects",
			allow: allowHomeSet,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := caldavREPORT(t, e, tc.path, ReportCalendarQuery)
			require.Equal(t, http.StatusMethodNotAllowed, rec.Code, "Body:\n%s", rec.Body.String())
			assert.Equal(t, tc.allow, rec.Header().Get("Allow"))
		})
	}

	task := []expectedDAVResponse{{
		href: taskHref,
		ok: map[xml.Name]string{
			davName("getetag"):       anyValue,
			calName("calendar-data"): anyValue,
		},
	}}
	// The filter and the hrefs are ignored, the task answers for itself.
	t.Run("task calendar-query", func(t *testing.T) {
		rec := caldavREPORT(t, e, taskHref, calendarQueryWithTodoFilter(`<C:prop-filter name="SUMMARY"><C:is-not-defined/></C:prop-filter>`))
		require.Equal(t, http.StatusMultiStatus, rec.Code, "Body:\n%s", rec.Body.String())
		assertDAVResponses(t, rec, etagOnly(taskHref))
	})
	t.Run("task calendar-multiget", func(t *testing.T) {
		rec := caldavREPORT(t, e, taskHref, ReportCalendarMultiget("/dav/projects/38/uid-caldav-test-child-task-2.ics"))
		require.Equal(t, http.StatusMultiStatus, rec.Code, "Body:\n%s", rec.Body.String())
		assertDAVResponses(t, rec, task)
	})
	t.Run("task sync-collection", func(t *testing.T) {
		assertDAVError(t, caldavREPORT(t, e, taskHref, syncCollection("")), davName("supported-report"))
	})
	t.Run("task unknown report", func(t *testing.T) {
		assertDAVError(t, caldavREPORT(t, e, taskHref, reportFreeBusy), davName("supported-report"))
	})

	for name, body := range map[string]string{
		"calendar-query":    ReportCalendarQuery,
		"calendar-multiget": ReportCalendarMultiget(taskHref),
		"sync-collection":   syncCollection(""),
		"unknown":           reportFreeBusy,
	} {
		t.Run("missing task "+name, func(t *testing.T) {
			rec := caldavREPORT(t, e, "/dav/projects/36/nonexistent-uid.ics", body)
			assert.Equal(t, http.StatusNotFound, rec.Code, "Body:\n%s", rec.Body.String())
		})
	}
}

// It used to answer with the collection itself.
func TestReportCalendarQueryOnEmptyCollection(t *testing.T) {
	e := setupTestEnv(t)

	rec := caldavREPORT(t, e, "/dav/projects/-1", ReportCalendarQuery)

	require.Equal(t, http.StatusMultiStatus, rec.Code, "Body:\n%s", rec.Body.String())
	assert.Empty(t, parseDAVResponses(t, rec))
}

// As in a PROPFIND, calendar-data stays explicit-only; sync-collection answers no properties.
func TestReportAllpropAndPropname(t *testing.T) {
	propname := func(r expectedDAVResponse) expectedDAVResponse {
		r = withPrincipalSets(r)
		for name := range r.ok {
			r.ok[name] = ""
		}
		return r
	}

	e := setupTestEnv(t)
	for name, tc := range map[string]struct {
		selector string
		expect   func(expectedDAVResponse) expectedDAVResponse
	}{
		"allprop": {
			selector: "<D:allprop/>",
			expect:   withPrincipalSets,
		},
		"propname": {
			selector: "<D:propname/>",
			expect:   propname,
		},
	} {
		task := tc.expect(expectTask(taskHref, "Title Caldav Test"))
		multiget := `<C:calendar-multiget xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">` + tc.selector +
			`<D:href>` + taskHref + `</D:href></C:calendar-multiget>`
		query := `<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">` + tc.selector +
			`<C:filter><C:comp-filter name="VCALENDAR"><C:comp-filter name="VTODO"/></C:comp-filter></C:filter></C:calendar-query>`

		t.Run(name+" multiget", func(t *testing.T) {
			rec := caldavREPORT(t, e, "/dav/projects/36", multiget)
			require.Equal(t, http.StatusMultiStatus, rec.Code, "Body:\n%s", rec.Body.String())
			assertDAVResponses(t, rec, []expectedDAVResponse{task})
		})

		t.Run(name+" calendar-query", func(t *testing.T) {
			want := project36Tasks()
			for i, r := range want {
				want[i] = tc.expect(r)
			}
			rec := caldavREPORT(t, e, "/dav/projects/36", query)
			require.Equal(t, http.StatusMultiStatus, rec.Code, "Body:\n%s", rec.Body.String())
			assertDAVResponses(t, rec, want)
		})

		t.Run(name+" calendar-query on the task", func(t *testing.T) {
			rec := caldavREPORT(t, e, taskHref, query)
			require.Equal(t, http.StatusMultiStatus, rec.Code, "Body:\n%s", rec.Body.String())
			assertDAVResponses(t, rec, []expectedDAVResponse{task})
		})

		t.Run(name+" sync-collection", func(t *testing.T) {
			rec := caldavREPORT(t, e, "/dav/projects/36", `<D:sync-collection xmlns:D="DAV:"><D:sync-token/><D:sync-level>1</D:sync-level>`+tc.selector+`</D:sync-collection>`)
			require.Equal(t, http.StatusMultiStatus, rec.Code, "Body:\n%s", rec.Body.String())
			var hrefs []string
			for _, r := range parseDAVResponses(t, rec) {
				hrefs = append(hrefs, r.Href)
				assert.Equal(t, map[int]map[xml.Name]xmlNode{200: {}}, r.Propstats, r.Href)
			}
			assert.ElementsMatch(t, project36TaskHrefs(), hrefs)
		})
	}
}

func TestReportCalendarQueryTimeRange(t *testing.T) {
	// The fixture tasks in project 36 are only due, on 2023-03-01 15:00 UTC.
	e := setupTestEnv(t)

	const (
		startAndDue = "/dav/projects/36/time-range-start-and-due.ics"
		startOnly   = "/dav/projects/36/time-range-start-only.ics"
		repeating   = "/dav/projects/36/time-range-repeating.ics"
	)
	rec := caldavPUT(t, e, startAndDue, NewVTodo("time-range-start-and-due", "Start and due").
		DtStart(time.Date(2031, time.June, 1, 10, 0, 0, 0, time.UTC)).
		Due(time.Date(2031, time.June, 3, 10, 0, 0, 0, time.UTC)).
		Build())
	require.Equal(t, http.StatusCreated, rec.Code, "Body:\n%s", rec.Body.String())
	rec = caldavPUT(t, e, startOnly, NewVTodo("time-range-start-only", "Start only").
		DtStart(time.Date(2031, time.June, 10, 10, 0, 0, 0, time.UTC)).
		Build())
	require.Equal(t, http.StatusCreated, rec.Code, "Body:\n%s", rec.Body.String())
	rec = caldavPUT(t, e, repeating, NewVTodo("time-range-repeating", "Repeating").
		Due(time.Date(2033, time.January, 3, 10, 0, 0, 0, time.UTC)).
		Build())
	require.Equal(t, http.StatusCreated, rec.Code, "Body:\n%s", rec.Body.String())
	// A PUT does not read RRULE.
	s := db.NewSession()
	defer s.Close()
	_, err := s.Where(builder.Eq{"uid": "time-range-repeating"}).
		Cols("repeat_after").
		Update(&models.Task{RepeatAfter: 7 * 24 * 3600})
	require.NoError(t, err)
	require.NoError(t, s.Commit())

	tests := []struct {
		name      string
		timeRange string
		hrefs     []string
	}{
		{
			name:      "between start and due",
			timeRange: `start="20310602T000000Z" end="20310602T120000Z"`,
			hrefs:     []string{startAndDue},
		},
		{
			name:      "around a start",
			timeRange: `start="20310605T000000Z" end="20310611T000000Z"`,
			hrefs:     []string{startOnly},
		},
		{
			name:      "after everything but the repeating task",
			timeRange: `start="20320101T000000Z" end="20320102T000000Z"`,
		},
		{
			// A superset: the series is not expanded, so any range after its first instance matches.
			name:      "after the first instance of a repeating task",
			timeRange: `start="20330201T000000Z" end="20330202T000000Z"`,
			hrefs:     []string{repeating},
		},
		{
			name:      "open start",
			timeRange: `end="20230302T000000Z"`,
			hrefs:     project36TaskHrefs(),
		},
		{
			name:      "open end",
			timeRange: `start="20310604T000000Z"`,
			hrefs: []string{
				startOnly,
				repeating,
			},
		},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			rec := caldavREPORT(t, e, "/dav/projects/36", calendarQueryWithTodoFilter(`<C:time-range `+tc.timeRange+`/>`))

			require.Equal(t, http.StatusMultiStatus, rec.Code, "Body:\n%s", rec.Body.String())
			assertDAVResponses(t, rec, etagOnly(tc.hrefs...))
		})
	}

	t.Run("a malformed time-range fails the valid-filter precondition", func(t *testing.T) {
		rec := caldavREPORT(t, e, "/dav/projects/36", calendarQueryWithTodoFilter(`<C:time-range start="2031-06-01"/>`))

		assertDAVError(t, rec, calName("valid-filter"))
	})
}

func TestReportCalendarQueryOtherComponents(t *testing.T) {
	query := func(compFilter string) string {
		return `<C:calendar-query xmlns:D="DAV:" xmlns:C="urn:ietf:params:xml:ns:caldav">
  <D:prop><D:getetag/></D:prop>
  <C:filter><C:comp-filter name="VCALENDAR">` + compFilter + `</C:comp-filter></C:filter>
</C:calendar-query>`
	}

	e := setupTestEnv(t)
	for _, tc := range []struct {
		name       string
		compFilter string
		hrefs      []string
	}{
		{
			// Clients that query events on every calendar get nothing, not an error.
			name:       "events",
			compFilter: `<C:comp-filter name="VEVENT"/>`,
		},
		{
			name:       "no events",
			compFilter: `<C:comp-filter name="VEVENT"><C:is-not-defined/></C:comp-filter>`,
			hrefs:      project36TaskHrefs(),
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := caldavREPORT(t, e, "/dav/projects/36", query(tc.compFilter))

			require.Equal(t, http.StatusMultiStatus, rec.Code, "Body:\n%s", rec.Body.String())
			assertDAVResponses(t, rec, etagOnly(tc.hrefs...))
		})
	}

	t.Run("a filter below the VTODO fails supported-filter", func(t *testing.T) {
		rec := caldavREPORT(t, e, "/dav/projects/36", calendarQueryWithTodoFilter(`<C:comp-filter name="VALARM"/>`))

		assertDAVError(t, rec, calName("supported-filter"))
	})
}
