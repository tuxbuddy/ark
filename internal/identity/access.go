package identity

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strconv"
	"time"

	"github.com/cloudwego/hertz/pkg/app"
	"github.com/tuxbuddy/ark/internal/cmdb"
)

type Project struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Role string `json:"role"`
}

// Directory is the only part of the Manage decision sent to the UI.
type Directory struct {
	State    string    `json:"state"`
	Global   bool      `json:"global"`
	Projects []Project `json:"projects"`
	Selected string    `json:"selected,omitempty"`
}
type decision struct {
	Directory
	Hosts    []cmdb.HostGrant `json:"hosts"`
	Clusters []string         `json:"clusters"`
}

var accessClient = &http.Client{
	Timeout:       3 * time.Second,
	CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
}

// Store the verified subject sealed to this session, without retaining the ID
// token or accepting a subject from the browser. Existing hash-only sessions
// need one fresh OIDC login when access checks are enabled.
func (a *Auth) sealSubject(s session, sub string) string {
	return base64.RawURLEncoding.EncodeToString(a.aead.Seal(nil, nil, []byte(sub), []byte("principal:"+a.realm+":"+s.Hash)))
}
func (a *Auth) openSubject(s session) string {
	buf, err := base64.RawURLEncoding.DecodeString(s.Principal)
	if err != nil {
		return ""
	}
	raw, err := a.aead.Open(nil, nil, buf, []byte("principal:"+a.realm+":"+s.Hash))
	if err != nil || hash(string(raw)) != s.Subject {
		return ""
	}
	return string(raw)
}

func (a *Auth) lookup(ctx context.Context, subject, project string, overview bool) (decision, error) {
	var out decision
	body, err := json.Marshal(map[string]any{"source": a.cfg.ManageSource, "issuer": a.cfg.Issuer, "subject": subject, "project_id": project, "overview": overview})
	if err != nil {
		return out, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.cfg.Endpoint+"/internal/v1/ark/access", bytes.NewReader(body))
	if err != nil {
		return out, err
	}
	req.Header.Set("Authorization", "Bearer "+a.cfg.AccessToken)
	req.Header.Set("Content-Type", "application/json")
	res, err := accessClient.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(res.Body, limit+1))
	if err != nil || res.StatusCode != 200 || len(raw) > limit || json.Unmarshal(raw, &out) != nil || out.Projects == nil {
		return out, errors.New("manage access unavailable")
	}
	return out, nil
}

func projectID(v string) bool {
	n, err := strconv.ParseUint(v, 10, 64)
	return err == nil && n > 0 && strconv.FormatUint(n, 10) == v
}

// Access is invoked after cookie authentication on every inventory operation.
// The header expresses a selection, never a role. Missing scope, unknown roles
// and stale selections fail closed. Logout must work even if Manage is down.
func (a *Auth) Access(operation string) app.HandlerFunc {
	return func(ctx context.Context, c *app.RequestContext) {
		if !a.cfg.ManageAccess {
			c.Next(ctx)
			return
		}
		subject := c.GetString("manage_subject")
		if subject == "" {
			cookie(c, sessionCookie, "", -1)
			reject(c, 401, "login_required")
			return
		}
		overview := operation == "me"
		project := string(c.GetHeader("X-Ark-Project"))
		if project != "" && !projectID(project) {
			reject(c, 403, "forbidden")
			return
		}
		out, err := a.lookup(ctx, subject, project, overview)
		if err != nil {
			reject(c, 503, "access_unavailable")
			return
		}
		if overview {
			c.Set("directory", out.Directory)
			c.Next(ctx)
			return
		}
		if out.State != "active" || (project != "" && out.Selected != project) {
			reject(c, 403, "forbidden")
			return
		}
		if out.Global && project == "" && out.Selected == "" {
			c.Next(ctx)
			return
		}
		switch operation {
		case "list", "detail", "types", "changes", "create", "update", "link", "unlink",
			"attrDefs", "relationKinds", "quality":
		default:
			reject(c, 403, "global_required")
			return
		}
		for _, p := range out.Projects {
			if p.ID != out.Selected || !projectID(p.ID) {
				continue
			}
			write := p.Role == "admin" || (out.Global && p.Role == "global")
			if !write && (p.Role != "member" || string(c.Method()) != http.MethodGet) {
				break
			}
			c.Next(cmdb.WithDepartment(ctx, cmdb.Department{ID: p.ID, Source: a.cfg.ManageSource, Write: write, Hosts: out.Hosts, Clusters: out.Clusters}))
			return
		}
		reject(c, 403, "forbidden")
	}
}
