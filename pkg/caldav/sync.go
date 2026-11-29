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
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	"code.vikunja.io/api/pkg/web"
)

// Clients hold tokens with this prefix.
const syncTokenPrefix = "data:,"

// ErrInvalidSyncToken tells the client to sync again from scratch (RFC 6578 §3.2).
var ErrInvalidSyncToken = errors.New("caldav: invalid sync token")

func (i *CalendarInfo) SyncToken() string {
	return syncTokenPrefix + i.ETag
}

// Changes are what changed in a calendar since a sync token.
type Changes struct {
	Calendar *CalendarInfo
	Changed  []*models.Task
	Deleted  []*models.Task
}

// GetChanges lists every object for an empty token.
func GetChanges(cal Calendar, a web.Auth, token string) (*Changes, error) {
	s := db.NewReadSession()
	defer s.Close()
	if err := checkRead(s, cal, a); err != nil {
		return nil, err
	}

	// Before the tasks: a change in between then shows up again in the next delta instead of never.
	info, err := describe(s, cal, a)
	if err != nil {
		return nil, err
	}

	if token == "" {
		tasks, err := cal.Tasks(s, a)
		if err != nil {
			return nil, err
		}
		return &Changes{
			Calendar: info,
			Changed:  tasks,
		}, nil
	}

	since, err := tokenTime(cal.Project(), token)
	if err != nil {
		return nil, err
	}
	// Checked before loading the tasks: clients poll with such tokens forever.
	deleted, tracked, err := cal.DeletedSince(s, since)
	if err != nil {
		return nil, err
	}
	if !tracked {
		return nil, fmt.Errorf("%w: calendar %d does not track deletions", ErrInvalidSyncToken, cal.Project().ID)
	}

	tasks, err := cal.Tasks(s, a)
	if err != nil {
		return nil, err
	}
	// Inclusive: tokens have second granularity. A re-reported task keeps its ETag, so clients skip it.
	var changed []*models.Task
	for _, t := range tasks {
		if !t.Updated.Before(since) || !t.Created.Before(since) {
			changed = append(changed, t)
		}
	}
	return &Changes{
		Calendar: info,
		Changed:  changed,
		Deleted:  deleted,
	}, nil
}

func tokenTime(p *models.Project, token string) (time.Time, error) {
	projectID, since, purgeGeneration, ok := parseSyncToken(token)
	if !ok {
		return time.Time{}, fmt.Errorf("%w: %q does not parse", ErrInvalidSyncToken, token)
	}
	if projectID != p.ID {
		return time.Time{}, fmt.Errorf("%w: it belongs to calendar %d", ErrInvalidSyncToken, projectID)
	}
	generation := int64(0)
	if !p.LastPurgedAt.IsZero() {
		generation = p.LastPurgedAt.Unix()
	}
	if purgeGeneration != generation {
		return time.Time{}, fmt.Errorf("%w: the calendar was purged since", ErrInvalidSyncToken)
	}
	// Deletions older than the retention window were purged, so the delta would miss them.
	if time.Since(since) > models.TrashRetention {
		return time.Time{}, fmt.Errorf("%w: older than the trash retention", ErrInvalidSyncToken)
	}
	return since, nil
}

func parseSyncToken(token string) (projectID int64, ts time.Time, purgeGeneration int64, ok bool) {
	// Quotes may sit outside or inside the data:, prefix.
	token = strings.TrimPrefix(token, `"`)
	token = strings.TrimSuffix(token, `"`)
	token = strings.TrimPrefix(token, syncTokenPrefix)
	token = strings.TrimPrefix(token, `"`)
	token = strings.TrimSuffix(token, `"`)

	if timestamp, generation, found := strings.Cut(token, ";purge="); found {
		var err error
		purgeGeneration, err = strconv.ParseInt(generation, 10, 64)
		if err != nil || purgeGeneration <= 0 {
			return 0, time.Time{}, 0, false
		}
		token = timestamp
	}

	// The last '-': project ids of pseudo calendars are negative.
	idx := strings.LastIndex(token, "-")
	if idx < 0 {
		return 0, time.Time{}, 0, false
	}

	pid, err := strconv.ParseInt(token[:idx], 10, 64)
	if err != nil {
		return 0, time.Time{}, 0, false
	}

	unixSec, err := strconv.ParseInt(token[idx+1:], 10, 64)
	if err != nil {
		return 0, time.Time{}, 0, false
	}

	return pid, time.Unix(unixSec, 0).UTC(), purgeGeneration, true
}
