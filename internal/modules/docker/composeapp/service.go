package composeapp

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path"
	"regexp"
	"sort"
	"strconv"
	"strings"

	"github.com/docker/docker/api/types/container"
	"github.com/docker/docker/api/types/filters"
	"gorm.io/gorm"

	apperr "github.com/ArkGravity/optimus/internal/infra/errors"
	"github.com/ArkGravity/optimus/internal/infra/gitsrc"
	"github.com/ArkGravity/optimus/internal/models"
	"github.com/ArkGravity/optimus/internal/modules/audit"
	"github.com/ArkGravity/optimus/internal/modules/credentials/gitrepo"
	dockerssh "github.com/ArkGravity/optimus/internal/modules/docker/client"
	"github.com/ArkGravity/optimus/internal/modules/docker/compose"
	"github.com/ArkGravity/optimus/internal/modules/docker/composefs"
	"github.com/ArkGravity/optimus/internal/modules/docker/host"
)

const (
	maxEnvKeys     = 200
	maxEnvValueLen = 8 << 10

	labelProject = "com.docker.compose.project"
	labelService = "com.docker.compose.service"
)

var (
	envKeyRe = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	shaRe    = regexp.MustCompile(`^[0-9a-fA-F]{40}$`)
)

// ContainerInfo is the slice of an Engine container the service needs.
type ContainerInfo struct {
	Service string
	Image   string
	State   string
}

// ContainersFunc lists the containers of a compose project on a host.
// Production uses the Engine API through the host tunnel.
type ContainersFunc func(ctx context.Context, actorID, hostID uint64, project string) ([]ContainerInfo, error)

// GitSource is the Credentials Git access service (gitrepo.Service). It
// decrypts repository credentials per call, audits their use with purpose,
// pins SSH host keys on first use and never returns secret material.
type GitSource interface {
	Meta(ctx context.Context, id uint64) (*gitrepo.Meta, error)
	Remote(ctx context.Context, actorID, id uint64, purpose string) (*gitsrc.Remote, map[string]string, error)
	Checkout(ctx context.Context, actorID, id uint64, branch, sha, purpose string) (*gitsrc.Tree, error)
}

// repoDirsMax caps the directories reported by RepoDirs.
const repoDirsMax = 500

type Service struct {
	repo       *Repo
	git        GitSource
	hosts      *host.Service
	cipher     host.Cipher
	containers ContainersFunc
	audit      *audit.Recorder
}

func NewService(repo *Repo, git GitSource, hosts *host.Service, cipher host.Cipher, rec *audit.Recorder) *Service {
	s := &Service{repo: repo, git: git, hosts: hosts, cipher: cipher, audit: rec}
	s.containers = s.engineContainers
	return s
}

// SetContainers replaces the Engine container listing; intended for tests.
func (s *Service) SetContainers(f ContainersFunc) {
	if f != nil {
		s.containers = f
	}
}

func (s *Service) Repo() *Repo { return s.repo }

// --- queries ---------------------------------------------------------------

func (s *Service) List(ctx context.Context, q ListQuery) (*ListResponse, error) {
	if q.Page < 1 {
		q.Page = 1
	}
	if q.PageSize < 1 || q.PageSize > 200 {
		q.PageSize = 20
	}
	rows, total, err := s.repo.List(ctx, q)
	if err != nil {
		return nil, err
	}
	out := make([]Summary, 0, len(rows))
	for i := range rows {
		out = append(out, toSummary(&rows[i]))
	}
	return &ListResponse{Items: out, Total: total, Page: q.Page, PageSize: q.PageSize}, nil
}

func (s *Service) Get(ctx context.Context, id uint64) (*Detail, error) {
	m, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	d := toSummary(m)
	return &d, nil
}

// --- mutations -------------------------------------------------------------

// Create validates the binding, then inserts it while holding shared locks on
// the repository and host rows so a concurrent delete cannot orphan the app.
func (s *Service) Create(ctx context.Context, actorID uint64, ip, ua string, req CreateRequest) (*Detail, error) {
	m := &models.DockerComposeApp{
		Name:        strings.TrimSpace(req.Name),
		Description: req.Description,
		RepoID:      req.RepoID,
		Branch:      strings.TrimSpace(req.Branch),
		HostID:      req.HostID,
		ProjectName: strings.TrimSpace(req.ProjectName),
	}
	if m.Name == "" {
		return nil, validation("docker.compose_app.name_required", "name is required")
	}
	if m.Branch == "" {
		return nil, validation("docker.compose_app.branch_required", "branch is required")
	}
	if !compose.ValidProject(m.ProjectName) {
		return nil, validation("docker.compose_app.project_invalid", "project name is invalid")
	}
	p, err := normalizePath(req.Path)
	if err != nil {
		return nil, err
	}
	m.Path = p

	if err := s.verifyBranch(ctx, actorID, m.RepoID, m.Branch); err != nil {
		return nil, err
	}
	if err := s.ensureProjectFree(ctx, actorID, m.HostID, m.ProjectName); err != nil {
		return nil, err
	}

	m.CreatedByUserID = ptrIfNonZero(actorID)
	err = s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		if err := s.lockParents(ctx, tx, m.RepoID, m.HostID); err != nil {
			return err
		}
		if err := s.repo.Create(ctx, tx, m); err != nil {
			return err
		}
		return s.recordTx(ctx, tx, actorID, "docker.compose_app.create", m.ID, ip, ua, map[string]any{
			"name": m.Name, "repo_id": m.RepoID, "branch": m.Branch, "path": m.Path,
			"host_id": m.HostID, "project_name": m.ProjectName,
		})
	})
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, m.ID)
}

// Update patches an application. host_id and project_name are rejected once
// the application has ever been deployed; the check repeats under the row lock
// so a concurrent first deploy cannot slip past it.
func (s *Service) Update(ctx context.Context, actorID uint64, ip, ua string, id uint64, req UpdateRequest) (*Detail, error) {
	cur, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	final := *cur
	fields := map[string]any{}
	var changed []string
	set := func(column string, value any) {
		fields[column] = value
		changed = append(changed, column)
	}

	if req.Name != nil {
		n := strings.TrimSpace(*req.Name)
		if n == "" {
			return nil, validation("docker.compose_app.name_required", "name is required")
		}
		if n != cur.Name {
			final.Name = n
			set("name", n)
		}
	}
	if req.Description != nil && *req.Description != cur.Description {
		final.Description = *req.Description
		set("description", *req.Description)
	}
	repoChanged, branchChanged := false, false
	if req.RepoID != nil && *req.RepoID != cur.RepoID {
		final.RepoID, repoChanged = *req.RepoID, true
		set("repo_id", final.RepoID)
	}
	if req.Branch != nil {
		b := strings.TrimSpace(*req.Branch)
		if b == "" {
			return nil, validation("docker.compose_app.branch_required", "branch is required")
		}
		if b != cur.Branch {
			final.Branch, branchChanged = b, true
			set("branch", b)
		}
	}
	if req.Path != nil {
		p, err := normalizePath(*req.Path)
		if err != nil {
			return nil, err
		}
		if p != cur.Path {
			final.Path = p
			set("path", p)
		}
	}
	hostChanged, projectChanged := false, false
	if req.HostID != nil && *req.HostID != cur.HostID {
		final.HostID, hostChanged = *req.HostID, true
		set("host_id", final.HostID)
	}
	if req.ProjectName != nil {
		pn := strings.TrimSpace(*req.ProjectName)
		if !compose.ValidProject(pn) {
			return nil, validation("docker.compose_app.project_invalid", "project name is invalid")
		}
		if pn != cur.ProjectName {
			final.ProjectName, projectChanged = pn, true
			set("project_name", pn)
		}
	}
	if (hostChanged || projectChanged) && cur.EverDeployed {
		return nil, immutableAfterDeploy()
	}
	if len(fields) == 0 {
		return s.Get(ctx, id)
	}

	if repoChanged || branchChanged {
		if err := s.verifyBranch(ctx, actorID, final.RepoID, final.Branch); err != nil {
			return nil, err
		}
	}
	if hostChanged || projectChanged {
		if err := s.ensureProjectFree(ctx, actorID, final.HostID, final.ProjectName); err != nil {
			return nil, err
		}
	}

	err = s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		locked, err := s.repo.GetForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		if hostChanged || projectChanged {
			if locked.EverDeployed {
				return immutableAfterDeploy()
			}
			// A running first up would otherwise deliver to the old target and
			// record success under the new one.
			active, err := s.repo.CountActiveDeployments(ctx, tx, id)
			if err != nil {
				return err
			}
			if active > 0 {
				return apperr.New(apperr.CodeDockerDeploymentBusy, "docker.compose_app.deployment_active",
					"host and project name cannot change while a deployment is pending or running")
			}
		}
		if repoChanged || hostChanged {
			rid, hid := uint64(0), uint64(0)
			if repoChanged {
				rid = final.RepoID
			}
			if hostChanged {
				hid = final.HostID
			}
			if err := s.lockParents(ctx, tx, rid, hid); err != nil {
				return err
			}
		}
		if err := s.repo.UpdateFields(ctx, tx, id, fields); err != nil {
			return err
		}
		return s.recordTx(ctx, tx, actorID, "docker.compose_app.update", id, ip, ua, map[string]any{
			"name": final.Name, "changed_fields": changed,
		})
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	return s.Get(ctx, id)
}

// PutEnv merges a change into the variable set: unset keys are removed first
// (unknown ones are ignored), then set keys are written. Values are sealed and
// never read back; the response and the audit payload carry key names only.
// env_revision is bumped only when the resulting map differs.
func (s *Service) PutEnv(ctx context.Context, actorID uint64, ip, ua string, id uint64, set map[string]string, unset []string) (*EnvKeys, error) {
	if len(set) == 0 && len(unset) == 0 {
		return nil, validation("docker.compose_app.env_empty_change", "specify variables to set or unset")
	}
	unsetKeys := make(map[string]struct{}, len(unset))
	for _, k := range unset {
		if !envKeyRe.MatchString(k) {
			return nil, validation("docker.compose_app.env_key_invalid", "variable names must match [A-Za-z_][A-Za-z0-9_]*")
		}
		unsetKeys[k] = struct{}{}
	}
	setKeys := make([]string, 0, len(set))
	for k, v := range set {
		if !envKeyRe.MatchString(k) {
			return nil, validation("docker.compose_app.env_key_invalid", "variable names must match [A-Za-z_][A-Za-z0-9_]*")
		}
		if len(v) > maxEnvValueLen {
			return nil, validation("docker.compose_app.env_value_too_long", "variable values must be at most 8 KiB")
		}
		if _, both := unsetKeys[k]; both {
			return nil, validation("docker.compose_app.env_conflict", "a variable cannot be set and unset in one request")
		}
		setKeys = append(setKeys, k)
	}
	sort.Strings(setKeys)
	unsetList := make([]string, 0, len(unsetKeys))
	for k := range unsetKeys {
		unsetList = append(unsetList, k)
	}
	sort.Strings(unsetList)

	var keys []string
	var revision int
	err := s.repo.Transaction(ctx, func(tx *gorm.DB) error {
		cur, err := s.repo.GetForUpdate(ctx, tx, id)
		if err != nil {
			return err
		}
		existing, err := s.EnvSecrets(ctx, cur)
		if err != nil {
			return err
		}
		merged := make(map[string]string, len(existing)+len(set))
		for k, v := range existing {
			if _, drop := unsetKeys[k]; !drop {
				merged[k] = v
			}
		}
		for k, v := range set {
			merged[k] = v
		}
		defer func() {
			for k := range existing {
				delete(existing, k)
			}
		}()
		if len(merged) > maxEnvKeys {
			return validation("docker.compose_app.env_too_many", fmt.Sprintf("at most %d variables are allowed", maxEnvKeys))
		}
		keys = make([]string, 0, len(merged))
		for k := range merged {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		revision = cur.EnvRevision
		if mapsEqual(existing, merged) {
			return nil
		}
		var enc []byte
		if len(merged) > 0 {
			plain, err := json.Marshal(merged)
			if err != nil {
				return apperr.New(apperr.CodeInternal, "credentials.crypto_seal_failed", "seal failed")
			}
			enc, err = s.cipher.Seal(plain)
			wipe(plain)
			if err != nil {
				return apperr.New(apperr.CodeInternal, "credentials.crypto_seal_failed", "seal failed")
			}
		}
		if err := s.repo.SetEnv(ctx, tx, id, enc, keys); err != nil {
			return err
		}
		revision = cur.EnvRevision + 1
		return s.recordTx(ctx, tx, actorID, "docker.compose_app.env", id, ip, ua, map[string]any{
			"name": cur.Name, "set_keys": setKeys, "unset_keys": unsetList,
		})
	})
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, notFound()
	}
	if err != nil {
		return nil, err
	}
	return &EnvKeys{Keys: keys, Revision: revision}, nil
}

func mapsEqual(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if w, ok := b[k]; !ok || w != v {
			return false
		}
	}
	return true
}

// EnvSecrets decrypts the application's variables for the deploy pipeline.
func (s *Service) EnvSecrets(_ context.Context, app *models.DockerComposeApp) (map[string]string, error) {
	out := map[string]string{}
	if len(app.EnvEnc) == 0 {
		return out, nil
	}
	plain, err := s.cipher.Open(app.EnvEnc)
	if err != nil {
		return nil, apperr.New(apperr.CodeInternal, "docker.compose_app.env_unreadable", "environment variables cannot be decrypted")
	}
	defer wipe(plain)
	if err := json.Unmarshal(plain, &out); err != nil {
		return nil, apperr.New(apperr.CodeInternal, "docker.compose_app.env_unreadable", "environment variables cannot be decrypted")
	}
	return out, nil
}

// --- Git views -------------------------------------------------------------

// Files returns the Compose files of the application directory at ref:
// "head" (branch HEAD), "deployed" (last deployed SHA, read from the deployed
// repository, branch and path) or a 40-hex SHA.
func (s *Service) Files(ctx context.Context, actorID, id uint64, ref string) (*FilesResponse, error) {
	app, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	ref = strings.TrimSpace(ref)
	sha := ""
	src := currentSource(app)
	switch {
	case ref == "" || ref == "head":
		ref = "head"
	case ref == "deployed":
		if app.LastDeployedSHA == "" {
			return nil, validation("docker.compose_app.not_deployed", "the application has not been deployed")
		}
		sha = app.LastDeployedSHA
		src = deployedSource(app)
	case shaRe.MatchString(ref):
		sha = strings.ToLower(ref)
	default:
		return nil, validation("docker.compose_app.invalid_ref", "ref must be head, deployed or a 40-character commit SHA")
	}
	tree, err := s.git.Checkout(ctx, actorID, src.RepoID, src.Branch, sha, "docker.compose.app.files")
	if err != nil {
		return nil, err
	}
	files, err := composefs.ComposeFiles(tree.FS, src.Path)
	if err != nil {
		return nil, err
	}
	out := make([]FileEntry, 0, len(files))
	for _, f := range files {
		out = append(out, FileEntry{Path: f.Path, Content: f.Content})
	}
	return &FilesResponse{Ref: ref, SHA: tree.SHA, Path: src.Path, Files: out}, nil
}

func currentSource(app *models.DockerComposeApp) Source {
	return Source{RepoID: app.RepoID, Branch: app.Branch, Path: app.Path}
}

// deployedSource returns the source of the delivered files, falling back to
// the current binding for each value that was never recorded.
func deployedSource(app *models.DockerComposeApp) Source {
	src := currentSource(app)
	if app.DeployedRepoID != nil {
		src.RepoID = *app.DeployedRepoID
	}
	if app.DeployedBranch != nil {
		src.Branch = *app.DeployedBranch
	}
	if app.DeployedPath != nil {
		src.Path = *app.DeployedPath
	}
	return src
}

// Status computes the live status on demand. Stopped and not-deployed
// applications make no remote calls.
func (s *Service) Status(ctx context.Context, actorID, id uint64) (*StatusResponse, error) {
	app, err := s.load(ctx, id)
	if err != nil {
		return nil, err
	}
	res := &StatusResponse{DeployedSHA: app.LastDeployedSHA, Services: []ServiceStatus{}}
	last, err := s.repo.LastDeployment(ctx, id)
	if err != nil {
		return nil, err
	}
	if last != nil {
		res.LastDeployment = &LastDeployment{
			ID: last.ID, Action: last.Action, Status: last.Status, CommitSHA: last.CommitSHA, FinishedAt: last.FinishedAt,
		}
	}
	in := statusInput{
		RuntimeState:        app.RuntimeState,
		DeployedSHA:         app.LastDeployedSHA,
		EnvRevision:         app.EnvRevision,
		DeployedEnvRevision: app.LastDeployedEnvRevision,
		SourceChanged:       app.EverDeployed && deployedSource(app) != currentSource(app),
	}
	if app.RuntimeState == "deployed" {
		up, err := s.repo.LastSuccessfulUp(ctx, id)
		if err != nil {
			return nil, err
		}
		if up != nil {
			in.Expected = map[string]string{}
			if err := json.Unmarshal(up.Services, &in.Expected); err != nil {
				in.Expected, in.ExpectedErr = nil, true
			}
		}
		in.HeadSHA, in.GitErr = s.headSHA(ctx, actorID, app)
		list, cerr := s.containers(ctx, actorID, app.HostID, app.ProjectName)
		if cerr != nil {
			in.HostErr = true
		} else {
			in.Actual = groupContainers(list)
		}
		res.Services = serviceStatuses(in.Expected, in.Actual, in.HostErr)
	}
	res.HeadSHA = in.HeadSHA
	res.Status, res.Reasons = computeStatus(in)
	if res.Reasons == nil {
		res.Reasons = []string{}
	}
	return res, nil
}

// --- helpers ---------------------------------------------------------------

func (s *Service) headSHA(ctx context.Context, actorID uint64, app *models.DockerComposeApp) (string, bool) {
	_, shas, err := s.git.Remote(ctx, actorID, app.RepoID, "docker.compose.app.status")
	if err != nil {
		return "", true
	}
	sha, ok := shas[app.Branch]
	return sha, !ok
}

// verifyBranch confirms the branch is advertised by the remote.
func (s *Service) verifyBranch(ctx context.Context, actorID, repoID uint64, branch string) error {
	rem, shas, err := s.git.Remote(ctx, actorID, repoID, "docker.compose.app.branch")
	if err != nil {
		return err
	}
	if _, ok := shas[branch]; ok {
		return nil
	}
	if rem != nil {
		for _, b := range rem.Branches {
			if b == branch {
				return nil
			}
		}
	}
	return apperr.New(apperr.CodeGitRefNotFound, "credentials.git_repo.ref_not_found", "git branch or revision not found")
}

// ensureProjectFree refuses a project name that already has containers on the
// host. The host must be reachable: an unverifiable name is not accepted.
func (s *Service) ensureProjectFree(ctx context.Context, actorID, hostID uint64, project string) error {
	list, err := s.containers(ctx, actorID, hostID, project)
	if err != nil {
		return err
	}
	if len(list) > 0 {
		return apperr.New(apperr.CodeDockerComposeProjectExists, "docker.compose_app.project_exists",
			"a compose project with this name already exists on the host")
	}
	return nil
}

// lockParents takes shared locks on live parents; zero IDs are skipped.
func (s *Service) lockParents(ctx context.Context, tx *gorm.DB, repoID, hostID uint64) error {
	if repoID != 0 {
		if err := s.repo.LockRepoShare(ctx, tx, repoID); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperr.New(apperr.CodeNotFound, "credentials.git_repo.not_found", "Git repository not found")
			}
			return err
		}
	}
	if hostID != 0 {
		if err := s.repo.LockHostShare(ctx, tx, hostID); err != nil {
			if errors.Is(err, gorm.ErrRecordNotFound) {
				return apperr.New(apperr.CodeNotFound, "docker.host.not_found", "Docker host not found")
			}
			return err
		}
	}
	return nil
}

func (s *Service) engineContainers(ctx context.Context, actorID, hostID uint64, project string) ([]ContainerInfo, error) {
	_, cli, cleanup, err := s.hosts.Connect(ctx, actorID, hostID, "docker.compose.status")
	if err != nil {
		return nil, err
	}
	defer cleanup()
	list, err := cli.ContainerList(ctx, container.ListOptions{
		All:     true,
		Filters: filters.NewArgs(filters.Arg("label", labelProject+"="+project)),
	})
	if err != nil {
		return nil, dockerssh.AppError(err)
	}
	out := make([]ContainerInfo, 0, len(list))
	for _, c := range list {
		out = append(out, ContainerInfo{Service: c.Labels[labelService], Image: c.Image, State: c.State})
	}
	return out, nil
}

func groupContainers(list []ContainerInfo) map[string]actualService {
	out := map[string]actualService{}
	for _, c := range list {
		a := out[c.Service]
		a.Total++
		if c.State == "running" {
			a.Running++
		}
		seen := false
		for _, i := range a.Images {
			if i == c.Image {
				seen = true
				break
			}
		}
		if !seen {
			a.Images = append(a.Images, c.Image)
		}
		out[c.Service] = a
	}
	return out
}

func serviceStatuses(expected map[string]string, actual map[string]actualService, hostErr bool) []ServiceStatus {
	names := map[string]struct{}{}
	for n := range expected {
		names[n] = struct{}{}
	}
	for n := range actual {
		names[n] = struct{}{}
	}
	sorted := make([]string, 0, len(names))
	for n := range names {
		sorted = append(sorted, n)
	}
	sort.Strings(sorted)
	out := make([]ServiceStatus, 0, len(sorted))
	for _, n := range sorted {
		a, have := actual[n]
		want, exp := expected[n]
		st := ServiceStatus{Name: n, ExpectedImage: want, Images: a.Images, Running: a.Running, Total: a.Total}
		if st.Images == nil {
			st.Images = []string{}
		}
		st.Drift = !hostErr && exp && serviceDrift(want, a, have)
		out = append(out, st)
	}
	return out
}

func (s *Service) load(ctx context.Context, id uint64) (*models.DockerComposeApp, error) {
	m, err := s.repo.Get(ctx, id)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, notFound()
	}
	return m, err
}

func (s *Service) recordTx(ctx context.Context, tx *gorm.DB, actorID uint64, action string, id uint64, ip, ua string, payload map[string]any) error {
	if s.audit == nil {
		return nil
	}
	return s.audit.WithTx(tx).Record(ctx, audit.Event{
		UserID: ptrIfNonZero(actorID), Action: action,
		TargetType: "docker.compose_app", TargetID: strconv.FormatUint(id, 10),
		Payload: payload, IP: ip, UserAgent: ua,
	})
}

func toSummary(m *models.DockerComposeApp) Summary {
	keys := []string(m.EnvKeys)
	if keys == nil {
		keys = []string{}
	}
	s := Summary{
		ID: m.ID, Name: m.Name, Description: m.Description,
		RepoID: m.RepoID, Branch: m.Branch, Path: m.Path,
		HostID: m.HostID, ProjectName: m.ProjectName,
		EnvKeys: keys, EnvRevision: m.EnvRevision,
		LastDeployedSHA: m.LastDeployedSHA, LastDeployedEnvRevision: m.LastDeployedEnvRevision,
		LastDeployStatus: m.LastDeployStatus, RuntimeState: m.RuntimeState, EverDeployed: m.EverDeployed,
		CreatedAt: m.CreatedAt, UpdatedAt: m.UpdatedAt,
	}
	if m.Repo != nil {
		s.RepoName = m.Repo.Name
	}
	if m.Host != nil {
		s.HostName = m.Host.Name
	}
	return s
}

// normalizePath trims the directory and defaults it to the repository root.
func normalizePath(p string) (string, error) {
	p = strings.TrimSpace(p)
	if p == "" || p == "." {
		return ".", nil
	}
	if !compose.ValidRelPath(p) {
		return "", validation("docker.compose_app.path_invalid", "path must be a relative directory inside the repository")
	}
	return path.Clean(p), nil
}

func wipe(b []byte) {
	for i := range b {
		b[i] = 0
	}
}

func validation(key, msg string) error { return apperr.New(apperr.CodeValidation, key, msg) }

func notFound() error {
	return apperr.New(apperr.CodeNotFound, "docker.compose_app.not_found", "compose application not found")
}

func immutableAfterDeploy() error {
	return validation("docker.compose_app.immutable_after_deploy",
		"host and project name cannot change after the application has been deployed")
}

func ptrIfNonZero(v uint64) *uint64 {
	if v == 0 {
		return nil
	}
	return &v
}

// RepoDirsResult lists directories holding a Compose file at a branch head.
type RepoDirsResult struct {
	Branch string   `json:"branch"`
	Dirs   []string `json:"dirs"`
}

// RepoDirs checks out the branch head of a Git repository and lists the
// directories that contain a Compose file, for the application form.
func (s *Service) RepoDirs(ctx context.Context, actorID, repoID uint64, branch string) (*RepoDirsResult, error) {
	branch = strings.TrimSpace(branch)
	if branch == "" {
		return nil, validation("docker.compose_app.branch_required", "branch is required")
	}
	tree, err := s.git.Checkout(ctx, actorID, repoID, branch, "", "docker.compose.repo_dirs")
	if err != nil {
		return nil, err
	}
	dirs, err := composefs.ComposeDirs(tree.FS, repoDirsMax)
	if err != nil {
		return nil, err
	}
	if dirs == nil {
		dirs = []string{}
	}
	return &RepoDirsResult{Branch: branch, Dirs: dirs}, nil
}
