package shared

import (
	"errors"
	"fmt"
	"sort"
)

// ProjectRelations returns a reciprocal, deduplicated view of legacy directed
// records. Reading the view never migrates or mutates the saved registry.
func ProjectRelations(c Config) (Config, error) {
	projects := append([]Project{}, c.Projects...)
	edges := make(map[string]map[string]bool, len(projects))
	for _, p := range projects {
		if _, exists := edges[p.ID]; exists {
			return c, fmt.Errorf("повторный id проекта %s", p.ID)
		}
		edges[p.ID] = map[string]bool{}
	}
	for _, p := range projects {
		for _, id := range p.Related {
			if id == p.ID {
				return c, fmt.Errorf("проект %s связан с самим собой; исправьте related в workspace.json", p.ID)
			}
			if _, exists := edges[id]; !exists {
				return c, fmt.Errorf("проект %s связан с неизвестным %s; исправьте related в workspace.json", p.ID, id)
			}
			edges[p.ID][id], edges[id][p.ID] = true, true
		}
	}
	for i := range projects {
		projects[i].Related = nil
		for id := range edges[projects[i].ID] {
			projects[i].Related = append(projects[i].Related, id)
		}
		sort.Strings(projects[i].Related)
	}
	c.Projects = projects
	return c, nil
}

// RelatedProjects selects only direct neighbours, never the transitive closure.
func RelatedProjects(c Config, id string) ([]Project, error) {
	c, err := ProjectRelations(c)
	if err != nil {
		return nil, err
	}
	var ids []string
	found := false
	for _, p := range c.Projects {
		if p.ID == id {
			ids, found = p.Related, true
			break
		}
	}
	if !found {
		return nil, fmt.Errorf("проект %q не зарегистрирован", id)
	}
	result := []Project{}
	for _, other := range ids {
		for _, p := range c.Projects {
			if p.ID == other {
				result = append(result, p)
				break
			}
		}
	}
	return result, nil
}

// ChangeProjectRelation resolves the current checkout when only one ID is
// supplied, then commits both directions under the same registry lock.
func (a *App) ChangeProjectRelation(dir string, ids []string, remove bool) (Project, Project, bool, error) {
	var p, q Project
	changed := false
	if len(ids) < 1 || len(ids) > 2 {
		return p, q, false, errors.New("adc project relate|unrelate [current-id] <other-id>")
	}
	err := a.Locked(func() error {
		c, err := a.Load()
		if err != nil {
			return err
		}
		if len(ids) == 1 {
			p, err = a.CapabilityProject(dir)
		} else {
			p, err = a.Project(c, ids[0])
		}
		if err != nil {
			return err
		}
		q, err = a.Project(c, ids[len(ids)-1])
		if err != nil {
			return err
		}
		if p.ID == q.ID {
			return errors.New("нельзя связать проект с самим собой")
		}
		c, err = ProjectRelations(c)
		if err != nil {
			return err
		}
		for i := range c.Projects {
			var other string
			switch c.Projects[i].ID {
			case p.ID:
				other = q.ID
			case q.ID:
				other = p.ID
			default:
				continue
			}
			related := c.Projects[i].Related
			exists := Contains(related, other)
			if remove && exists {
				kept := []string{}
				for _, id := range related {
					if id != other {
						kept = append(kept, id)
					}
				}
				c.Projects[i].Related = kept
				changed = true
			} else if !remove && !exists {
				c.Projects[i].Related = append(related, other)
				sort.Strings(c.Projects[i].Related)
				changed = true
			}
		}
		// Also persist reciprocal legacy records on a repeated operation.
		return a.Save(c)
	})
	return p, q, changed, err
}
