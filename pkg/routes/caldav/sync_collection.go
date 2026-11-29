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

package caldav

import (
	"net/http"
	"strings"

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/user"
	"github.com/labstack/echo/v5"
)

// extractSyncTokenFromBody pulls the <D:sync-token> text content from the
// raw REPORT body. Returns "" if not present.
func extractSyncTokenFromBody(body string) string {
	const openTag = "<sync-token>"
	const openTagNS = ":sync-token>"
	lower := strings.ToLower(body)

	for _, open := range []string{openTag, openTagNS} {
		startIdx := strings.Index(lower, strings.ToLower(open))
		if startIdx < 0 {
			continue
		}
		valueStart := startIdx + len(open)
		endIdx := strings.Index(body[valueStart:], "<")
		if endIdx < 0 {
			continue
		}
		return strings.TrimSpace(body[valueStart : valueStart+endIdx])
	}
	return ""
}

func requestsCalendarData(body string) bool {
	return strings.Contains(body, "calendar-data")
}

func handleSyncCollectionReport(c *echo.Context, body string, u *user.User, calendar caldavpkg.Calendar) error {
	changes, err := caldavpkg.GetChanges(calendar, u, extractSyncTokenFromBody(body))
	if err != nil {
		return writeError(c, err)
	}
	return writeSyncResponse(c, changes, requestsCalendarData(body))
}

// writeSyncResponse writes the RFC 6578 §3.8/3.9 207 Multistatus response:
// changed tasks as 200 entries, deleted tasks as 404 entries.
func writeSyncResponse(c *echo.Context, changes *caldavpkg.Changes, includeCalendarData bool) error {
	project := changes.Calendar.Calendar.Project()
	ms := multistatus{
		syncToken: changes.Calendar.SyncToken(),
		responses: make([]msResponse, 0, len(changes.Changed)+len(changes.Deleted)),
	}

	for _, t := range changes.Changed {
		props := []prop{{name: davName("getetag"), value: textValue(caldavpkg.TaskETag(t))}}
		if includeCalendarData {
			calData := caldavpkg.RenderCalendar(project, []*models.Task{t})
			props = append(props, prop{name: calDAVName("calendar-data"), value: textValue(calData)})
		}
		ms.responses = append(ms.responses, propResponse(taskURL(project.ID, t), props, nil))
	}

	for _, d := range changes.Deleted {
		ms.responses = append(ms.responses, statusResponse{
			href:   taskURL(project.ID, d),
			status: http.StatusNotFound,
		})
	}

	return writeMultistatus(c, ms)
}
