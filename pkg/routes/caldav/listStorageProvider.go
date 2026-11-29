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
	"net/url"
	"strconv"
	"strings"
	"time"

	caldavpkg "code.vikunja.io/api/pkg/caldav"
	"code.vikunja.io/api/pkg/db"
	"code.vikunja.io/api/pkg/models"
	user2 "code.vikunja.io/api/pkg/user"
	"github.com/samedi/caldav-go/data"
	"github.com/samedi/caldav-go/errs"
	"github.com/samedi/caldav-go/lib"
)

// DavBasePath is the base url path
const DavBasePath = `/dav`

// ProjectBasePath is the base path for all projects resources
const ProjectBasePath = DavBasePath + `/projects`

// PrincipalBasePath is the base path for all principal resources
const PrincipalBasePath = DavBasePath + `/principals`

// ProjectHomeSetPath is the CalDAV home-set path Apple clients use after discovery.
const ProjectHomeSetPath = ProjectBasePath + `/`

// VikunjaCaldavProjectStorage serves caldav-go's PROPFIND and REPORT reads; every
// access decision is the calendar's.
type VikunjaCaldavProjectStorage struct {
	user   *user2.User
	target target
	// nil for the entry, the principal and the home set
	calendar caldavpkg.Calendar
	// the object a task URL names
	uid string
	// nil until loaded, and for a calendar without tasks
	tasks []*models.Task
}

// newStorage is the only way the caldav-go storage gets built.
func newStorage(u *user2.User, t target) *VikunjaCaldavProjectStorage {
	storage := &VikunjaCaldavProjectStorage{user: u, target: t}
	switch t := t.(type) {
	case collectionTarget:
		storage.calendar = t.calendar
	case taskTarget:
		storage.calendar = t.collection.calendar
		storage.uid = t.uid
	}
	return storage
}

// GetResources returns either all projects, links to the principal, or only one project, depending on the request
func (vcls *VikunjaCaldavProjectStorage) GetResources(rpath string, withChildren bool) ([]data.Resource, error) {
	switch vcls.target.(type) {
	case entryTarget:
		r := data.NewResource(withTrailingSlash(rpath), &VikunjaProjectResourceAdapter{
			isPrincipal:  true,
			isCollection: true,
		})
		return []data.Resource{r}, nil
	case principalTarget:
		// The principal answers with the home set and nothing else.
		r := data.NewResource(ProjectHomeSetPath, &VikunjaProjectResourceAdapter{
			isPrincipal:  true,
			isCollection: true,
		})
		return []data.Resource{r}, nil
	}

	if vcls.calendar != nil {
		rr, err := vcls.calendarResource(true)
		if err != nil {
			return nil, err
		}
		project := vcls.calendar.Project()
		r := data.NewResource(vcls.hrefFor(rpath), &rr)
		r.Name = project.Title
		r.Color = caldavpkg.AppleColor(project.HexColor)

		if !withChildren {
			return []data.Resource{r}, nil
		}

		resources := []data.Resource{r}
		emitted := make(map[string]bool, len(vcls.tasks))
		for _, task := range vcls.tasks {
			// tasks.uid has no unique index, so two same-UID tasks would map to one href.
			href := taskURL(project.ID, task)
			if emitted[href] {
				continue
			}
			emitted[href] = true
			addTaskResource(project.ID, task, &VikunjaProjectResourceAdapter{task: task}, &resources)
		}
		return resources, nil
	}

	if !withChildren {
		r := data.NewResource(withTrailingSlash(rpath), &VikunjaProjectResourceAdapter{
			isPrincipal:  true,
			isCollection: true,
		})
		return []data.Resource{r}, nil
	}

	s := db.NewSession()
	defer s.Close()

	theprojects, _, _, err := (&models.Project{}).ReadAll(s, vcls.user, "", -1, 50)
	if err != nil {
		_ = s.Rollback()
		return nil, err
	}
	if err := s.Commit(); err != nil {
		return nil, err
	}

	var resources []data.Resource
	for _, l := range theprojects.([]*models.Project) {
		rr := VikunjaProjectResourceAdapter{
			project:      l,
			isCollection: true,
		}
		r := data.NewResource(ProjectBasePath+"/"+strconv.FormatInt(l.ID, 10), &rr)
		r.Name = l.Title
		r.Color = caldavpkg.AppleColor(l.HexColor)
		resources = append(resources, r)
	}

	return resources, nil
}

func withTrailingSlash(path string) string {
	if path == "" {
		return ProjectHomeSetPath
	}
	if strings.HasSuffix(path, "/") {
		return path
	}
	return path + "/"
}

func principalPathForUser(username string) string {
	return withTrailingSlash(PrincipalBasePath + `/` + username)
}

// GetResourcesByList resolves the hrefs of a calendar-multiget; hrefs outside
// the requested calendar are not its objects.
func (vcls *VikunjaCaldavProjectStorage) GetResourcesByList(rpaths []string) ([]data.Resource, error) {
	if vcls.calendar == nil {
		return nil, nil
	}
	projectID := vcls.calendar.Project().ID

	var uids []string
	for _, path := range rpaths {
		parts := strings.Split(path, "/")
		if len(parts) < 5 || !strings.HasSuffix(parts[4], ".ics") || parts[3] != strconv.FormatInt(projectID, 10) {
			continue
		}
		// echo does not decode path params either, so hrefs travel percent-encoded end to end.
		uid, err := url.PathUnescape(strings.TrimSuffix(parts[4], ".ics"))
		if err != nil || uid == "" {
			continue
		}
		uids = append(uids, uid)
	}
	if len(uids) == 0 {
		return nil, nil
	}

	tasks, err := caldavpkg.GetObjects(vcls.calendar, vcls.user, uids)
	if errors.Is(err, caldavpkg.ErrNotFound) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}

	var resources []data.Resource
	emitted := make(map[string]bool, len(tasks))
	for _, task := range tasks {
		// tasks.uid has no unique index, so two same-UID tasks would map to one href.
		href := taskURL(projectID, task)
		if emitted[href] {
			continue
		}
		emitted[href] = true
		addTaskResource(projectID, task, &VikunjaProjectResourceAdapter{task: task}, &resources)
	}
	return resources, nil
}

// GetResourcesByFilters fetches a project of resources with a filter
func (vcls *VikunjaCaldavProjectStorage) GetResourcesByFilters(rpath string, filter *data.ResourceFilter) ([]data.Resource, error) {
	// Pinned: a calendar whose tasks were not loaded yet, or that has none, answers with itself.
	if vcls.tasks != nil {
		var resources []data.Resource
		for _, task := range vcls.tasks {
			r := data.NewResource(taskURL(vcls.calendar.Project().ID, task), &VikunjaProjectResourceAdapter{task: task})
			r.Name = task.Title
			if !matchesTodoFilter(filter, &r) {
				continue
			}
			resources = append(resources, r)
		}
		return resources, nil
	}

	if vcls.calendar == nil {
		return nil, errs.ResourceNotFoundError
	}
	rr, err := vcls.calendarResource(false)
	if err != nil {
		return nil, err
	}
	r := data.NewResource(vcls.hrefFor(rpath), &rr)
	r.Name = vcls.calendar.Project().Title
	return []data.Resource{r}, nil
}

// caldav-go only evaluates time-range on VEVENTs, so a VTODO query with one would match
// nothing. Those keep getting every task, the client narrows them down itself.
func matchesTodoFilter(filter *data.ResourceFilter, r *data.Resource) bool {
	if filter == nil || filter.GetTimeRangeFilter() != nil {
		return true
	}
	return filter.Match(todoResource{r})
}

// caldav-go reports every non-collection resource as a VEVENT.
type todoResource struct {
	*data.Resource
}

func (todoResource) ComponentName() string {
	return lib.VTODO
}

// WebDAV requires every Depth: 1 child to live under the collection's own URI.
func taskURL(collectionProjectID int64, task *models.Task) string {
	return ProjectBasePath + "/" + strconv.FormatInt(collectionProjectID, 10) + `/` + encodeURIPathSegment(task.UID) + `.ics`
}

// url.PathEscape leaves & alone, and caldav-go writes hrefs into XML unescaped.
func encodeURIPathSegment(segment string) string {
	return strings.ReplaceAll(url.PathEscape(segment), "&", "%26")
}

// caldav-go builds rpath from the decoded request path, so echoing it back for a
// task resource would undo the encoding taskURL applied.
func (vcls *VikunjaCaldavProjectStorage) hrefFor(rpath string) string {
	if strings.HasSuffix(rpath, ".ics") && vcls.calendar != nil && vcls.uid != "" {
		return taskURL(vcls.calendar.Project().ID, &models.Task{UID: vcls.uid})
	}
	return rpath
}

// GetResource fetches a single resource
func (vcls *VikunjaCaldavProjectStorage) GetResource(rpath string) (*data.Resource, bool, error) {
	if vcls.calendar == nil {
		return nil, false, errs.ResourceNotFoundError
	}

	if vcls.uid != "" {
		task, err := caldavpkg.GetObject(vcls.calendar, vcls.user, vcls.uid)
		if err != nil {
			return nil, false, toLibraryError(err)
		}
		r := data.NewResource(vcls.hrefFor(rpath), &VikunjaProjectResourceAdapter{task: task})
		return &r, true, nil
	}

	rr, err := vcls.calendarResource(true)
	if err != nil {
		return nil, false, err
	}
	r := data.NewResource(rpath, &rr)
	return &r, true, nil
}

// GetShallowResource gets a resource without children
func (vcls *VikunjaCaldavProjectStorage) GetShallowResource(rpath string) (*data.Resource, bool, error) {
	return vcls.GetResource(rpath)
}

// Writes never reach caldav-go: PUT and DELETE are served in-house.
var errWriteThroughLibrary = errors.New("caldav: writes do not go through caldav-go")

// CreateResource only satisfies data.Storage.
func (vcls *VikunjaCaldavProjectStorage) CreateResource(string, string) (*data.Resource, error) {
	return nil, errWriteThroughLibrary
}

// UpdateResource only satisfies data.Storage.
func (vcls *VikunjaCaldavProjectStorage) UpdateResource(string, string) (*data.Resource, error) {
	return nil, errWriteThroughLibrary
}

// DeleteResource only satisfies data.Storage.
func (vcls *VikunjaCaldavProjectStorage) DeleteResource(string) error {
	return errWriteThroughLibrary
}

func (vcls *VikunjaCaldavProjectStorage) calendarResource(isCollection bool) (VikunjaProjectResourceAdapter, error) {
	tasks, err := caldavpkg.ListObjects(vcls.calendar, vcls.user)
	if err != nil {
		return VikunjaProjectResourceAdapter{}, toLibraryError(err)
	}
	if len(tasks) > 0 {
		vcls.tasks = tasks
	}
	return VikunjaProjectResourceAdapter{
		project:      vcls.calendar.Project(),
		projectTasks: vcls.tasks,
		isCollection: isCollection,
	}, nil
}

// VikunjaProjectResourceAdapter holds the actual resource
type VikunjaProjectResourceAdapter struct {
	project      *models.Project
	projectTasks []*models.Task
	task         *models.Task

	isPrincipal  bool
	isCollection bool

	// Rendered once per request: a multistatus response asks for it per requested property.
	content *string
}

// IsCollection checks if the resoure in the adapter is a collection
func (vlra *VikunjaProjectResourceAdapter) IsCollection() bool {
	return vlra.isCollection
}

// IsCalendar is false for the home sets, which only contain the project calendars.
func (vlra *VikunjaProjectResourceAdapter) IsCalendar() bool {
	return !vlra.isPrincipal
}

// CalculateEtag returns the etag of a resource
func (vlra *VikunjaProjectResourceAdapter) CalculateEtag() string {
	if vlra.task != nil {
		return caldavpkg.TaskETag(vlra.task)
	}
	if vlra.project == nil {
		return ""
	}
	return caldavpkg.CalendarETag(vlra.project, vlra.projectTasks)
}

// GetContent returns the content string of a resource (a task in our case)
func (vlra *VikunjaProjectResourceAdapter) GetContent() string {
	if vlra.content == nil {
		content := vlra.renderContent()
		vlra.content = &content
	}
	return *vlra.content
}

func (vlra *VikunjaProjectResourceAdapter) renderContent() string {
	if vlra.project != nil && vlra.projectTasks != nil {
		return caldavpkg.RenderCalendar(vlra.project, vlra.projectTasks)
	}
	if vlra.task != nil {
		return caldavpkg.RenderTask(vlra.task)
	}
	return ""
}

// GetContentSize is the size of a caldav content
func (vlra *VikunjaProjectResourceAdapter) GetContentSize() int64 {
	return int64(len(vlra.GetContent()))
}

// GetModTime returns when the resource was last modified
func (vlra *VikunjaProjectResourceAdapter) GetModTime() time.Time {
	if vlra.task != nil {
		return vlra.task.Updated
	}
	if vlra.project != nil {
		return vlra.project.Updated
	}
	return time.Time{}
}

func addTaskResource(collectionProjectID int64, task *models.Task, rr *VikunjaProjectResourceAdapter, resources *[]data.Resource) {
	taskResourceInstance := data.NewResource(taskURL(collectionProjectID, task), rr)
	taskResourceInstance.Name = task.Title
	*resources = append(*resources, taskResourceInstance)
}
