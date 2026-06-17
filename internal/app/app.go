package app

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	_ "github.com/lib/pq"
)

type Server struct {
	mux   *http.ServeMux
	store projectStore
	auth  authenticator
}

type projectStore interface {
	listProjects(userID string) ([]Project, error)
	createProject(userID, name, description string) (Project, error)
	archiveProject(userID, projectID string) (Project, error)
	boardSnapshot(userID, projectID string) (map[string]any, error)
	createCard(userID string, input CardMutation) (Card, error)
	updateCard(userID, cardID string, input CardMutation) (Card, error)
	moveCard(userID, cardID, toColumnID, blockedReason string, version int) (Card, error)
	deleteCard(userID, cardID string) error
}

type postgresStore struct {
	db *sql.DB
}

const projectSchema = `
CREATE TABLE IF NOT EXISTS project_dashboard_workspaces (
	id TEXT PRIMARY KEY,
	user_id TEXT NOT NULL UNIQUE
);

CREATE TABLE IF NOT EXISTS project_dashboard_projects (
	id TEXT PRIMARY KEY,
	workspace_id TEXT NOT NULL REFERENCES project_dashboard_workspaces(id),
	name TEXT NOT NULL,
	description TEXT NOT NULL,
	status TEXT NOT NULL,
	created_at TIMESTAMPTZ NOT NULL,
	updated_at TIMESTAMPTZ NOT NULL
);

CREATE TABLE IF NOT EXISTS project_dashboard_boards (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL UNIQUE REFERENCES project_dashboard_projects(id)
);

CREATE TABLE IF NOT EXISTS project_dashboard_columns (
	id TEXT PRIMARY KEY,
	board_id TEXT NOT NULL REFERENCES project_dashboard_boards(id),
	name TEXT NOT NULL,
	type TEXT NOT NULL,
	sort_order INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS project_dashboard_cards (
	id TEXT PRIMARY KEY,
	project_id TEXT NOT NULL REFERENCES project_dashboard_projects(id),
	board_id TEXT NOT NULL REFERENCES project_dashboard_boards(id),
	column_id TEXT NOT NULL REFERENCES project_dashboard_columns(id),
	title TEXT NOT NULL,
	description TEXT NOT NULL,
	assignee_id TEXT NOT NULL DEFAULT '',
	priority TEXT NOT NULL,
	due_date TEXT NOT NULL DEFAULT '',
	blocked_reason TEXT NOT NULL DEFAULT '',
	sort_order INTEGER NOT NULL,
	version INTEGER NOT NULL,
	completed_at TIMESTAMPTZ
);

ALTER TABLE project_dashboard_cards ADD COLUMN IF NOT EXISTS category TEXT NOT NULL DEFAULT 'task';
ALTER TABLE project_dashboard_cards ADD COLUMN IF NOT EXISTS tags JSONB NOT NULL DEFAULT '[]'::jsonb;
`

type AuthConfig struct {
	JWKSURL  string
	Issuer   string
	Audience string
}

type authenticator interface {
	userID(r *http.Request) (string, bool)
}

type unsignedTestAuthenticator struct{}

type jwksAuthenticator struct {
	config AuthConfig
}

type Project struct {
	ID          string    `json:"id"`
	WorkspaceID string    `json:"workspace_id"`
	Name        string    `json:"name"`
	Description string    `json:"description"`
	Status      string    `json:"status"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

type Board struct {
	ID        string `json:"id"`
	ProjectID string `json:"project_id"`
}

type Column struct {
	ID        string `json:"id"`
	BoardID   string `json:"board_id"`
	Name      string `json:"name"`
	Type      string `json:"type"`
	SortOrder int    `json:"sort_order"`
}

type Card struct {
	ID            string     `json:"id"`
	ProjectID     string     `json:"project_id"`
	BoardID       string     `json:"board_id"`
	ColumnID      string     `json:"column_id"`
	Title         string     `json:"title"`
	Description   string     `json:"description"`
	Category      string     `json:"category"`
	AssigneeID    string     `json:"assignee_id,omitempty"`
	Priority      string     `json:"priority"`
	Tags          []string   `json:"tags"`
	DueDate       string     `json:"due_date,omitempty"`
	BlockedReason string     `json:"blocked_reason,omitempty"`
	SortOrder     int        `json:"sort_order"`
	Version       int        `json:"version"`
	CompletedAt   *time.Time `json:"completed_at,omitempty"`
}

type CardMutation struct {
	ProjectID     string
	ColumnID      string
	Title         string
	Description   string
	Category      string
	AssigneeID    string
	Priority      string
	Tags          []string
	DueDate       string
	BlockedReason string
	Version       int
}

type memoryStore struct {
	mu                  sync.RWMutex
	workspaceIDByUserID map[string]string
	projectsByID        map[string]Project
	boardsByProjectID   map[string]Board
	columnsByBoardID    map[string][]Column
	cardsByID           map[string]Card
}

func NewServer() http.Handler {
	return newServer(newMemoryStore(), unsignedTestAuthenticator{})
}

func NewServerWithAuthConfig(config AuthConfig) http.Handler {
	return newServer(newMemoryStore(), jwksAuthenticator{config: config})
}

func NewServerWithDatabaseURL(databaseURL string) (http.Handler, error) {
	db, err := sql.Open("postgres", databaseURL)
	if err != nil {
		return nil, err
	}
	if err := db.Ping(); err != nil {
		_ = db.Close()
		return nil, err
	}
	if _, err := db.Exec(projectSchema); err != nil {
		_ = db.Close()
		return nil, err
	}
	return newServer(&postgresStore{db: db}, unsignedTestAuthenticator{}), nil
}

func NewServerFromEnvironment() (http.Handler, error) {
	store := projectStore(newMemoryStore())
	if databaseURL := os.Getenv("DATABASE_URL"); databaseURL != "" {
		handler, err := NewServerWithDatabaseURL(databaseURL)
		if err != nil {
			return nil, err
		}
		store = handler.(*Server).store
	}

	jwksURL := os.Getenv("AUTH_JWKS_URL")
	if jwksURL == "" {
		return newServer(store, unsignedTestAuthenticator{}), nil
	}
	issuer := os.Getenv("AUTH_ISSUER")
	if issuer == "" {
		issuer = "https://auth.yi-flow.com"
	}
	audience := os.Getenv("AUTH_AUDIENCE")
	if audience == "" {
		audience = "project-dashboard"
	}
	return newServer(store, jwksAuthenticator{config: AuthConfig{
		JWKSURL:  jwksURL,
		Issuer:   issuer,
		Audience: audience,
	}}), nil
}

func newMemoryStore() *memoryStore {
	return &memoryStore{
		workspaceIDByUserID: map[string]string{},
		projectsByID:        map[string]Project{},
		boardsByProjectID:   map[string]Board{},
		columnsByBoardID:    map[string][]Column{},
		cardsByID:           map[string]Card{},
	}
}

func newServer(store projectStore, auth authenticator) http.Handler {
	server := &Server{
		mux:   http.NewServeMux(),
		store: store,
		auth:  auth,
	}
	server.routes()
	return server
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	s.mux.ServeHTTP(w, r)
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/health", s.handleHealth)
	s.mux.HandleFunc("GET /api/projects", s.handleListProjects)
	s.mux.HandleFunc("POST /api/projects", s.handleCreateProject)
	s.mux.HandleFunc("PATCH /api/projects/{projectID}/archive", s.handleArchiveProject)
	s.mux.HandleFunc("GET /api/projects/{projectID}/board", s.handleBoard)
	s.mux.HandleFunc("POST /api/cards", s.handleCreateCard)
	s.mux.HandleFunc("PATCH /api/cards/{cardID}", s.handleUpdateCard)
	s.mux.HandleFunc("POST /api/cards/{cardID}/move", s.handleMoveCard)
	s.mux.HandleFunc("DELETE /api/cards/{cardID}", s.handleDeleteCard)
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]string{"status": "ok"})
}

func (s *Server) handleListProjects(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.auth.userID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_access_token")
		return
	}
	projects, err := s.store.listProjects(userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "list_projects_failed")
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"projects": projects})
}

func (s *Server) handleCreateProject(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.auth.userID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_access_token")
		return
	}
	var request struct {
		Name        string `json:"name"`
		Description string `json:"description"`
	}
	if err := decodeRequest(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json")
		return
	}
	request.Name = strings.TrimSpace(request.Name)
	if request.Name == "" {
		writeError(w, http.StatusBadRequest, "missing_name")
		return
	}

	project, err := s.store.createProject(userID, request.Name, strings.TrimSpace(request.Description))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "create_project_failed")
		return
	}
	writeJSON(w, http.StatusCreated, project)
}

func (s *Server) handleArchiveProject(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.auth.userID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_access_token")
		return
	}
	project, err := s.store.archiveProject(userID, r.PathValue("projectID"))
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, http.StatusNotFound, "project_not_found")
			return
		}
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, project)
}

func (s *Server) handleBoard(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.auth.userID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_access_token")
		return
	}
	projectID := r.PathValue("projectID")
	board, err := s.store.boardSnapshot(userID, projectID)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, http.StatusNotFound, "project_not_found")
			return
		}
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	writeJSON(w, http.StatusOK, board)
}

func (s *Server) handleCreateCard(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.auth.userID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_access_token")
		return
	}
	var request struct {
		ProjectID     string   `json:"project_id"`
		ColumnID      string   `json:"column_id"`
		Title         string   `json:"title"`
		Description   string   `json:"description"`
		Category      string   `json:"category"`
		AssigneeID    string   `json:"assignee_id"`
		Priority      string   `json:"priority"`
		Tags          []string `json:"tags"`
		DueDate       string   `json:"due_date"`
		BlockedReason string   `json:"blocked_reason"`
	}
	if err := decodeRequest(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json")
		return
	}
	card, err := s.store.createCard(userID, CardMutation{
		ProjectID:     request.ProjectID,
		ColumnID:      request.ColumnID,
		Title:         strings.TrimSpace(request.Title),
		Description:   strings.TrimSpace(request.Description),
		Category:      strings.TrimSpace(request.Category),
		AssigneeID:    strings.TrimSpace(request.AssigneeID),
		Priority:      strings.TrimSpace(request.Priority),
		Tags:          normalizeTags(request.Tags),
		DueDate:       strings.TrimSpace(request.DueDate),
		BlockedReason: strings.TrimSpace(request.BlockedReason),
	})
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, http.StatusNotFound, "project_not_found")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusCreated, card)
}

func (s *Server) handleUpdateCard(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.auth.userID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_access_token")
		return
	}
	var request struct {
		ColumnID      string   `json:"column_id"`
		Title         string   `json:"title"`
		Description   string   `json:"description"`
		Category      string   `json:"category"`
		AssigneeID    string   `json:"assignee_id"`
		Priority      string   `json:"priority"`
		Tags          []string `json:"tags"`
		DueDate       string   `json:"due_date"`
		BlockedReason string   `json:"blocked_reason"`
		Version       int      `json:"version"`
	}
	if err := decodeRequest(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json")
		return
	}
	card, err := s.store.updateCard(userID, r.PathValue("cardID"), CardMutation{
		ColumnID:      request.ColumnID,
		Title:         strings.TrimSpace(request.Title),
		Description:   strings.TrimSpace(request.Description),
		Category:      strings.TrimSpace(request.Category),
		AssigneeID:    strings.TrimSpace(request.AssigneeID),
		Priority:      strings.TrimSpace(request.Priority),
		Tags:          normalizeTags(request.Tags),
		DueDate:       strings.TrimSpace(request.DueDate),
		BlockedReason: strings.TrimSpace(request.BlockedReason),
		Version:       request.Version,
	})
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, http.StatusNotFound, "card_not_found")
			return
		}
		if errors.Is(err, errConflict) {
			writeError(w, http.StatusConflict, "version_conflict")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, card)
}

func (s *Server) handleMoveCard(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.auth.userID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_access_token")
		return
	}
	var request struct {
		ToColumnID    string `json:"to_column_id"`
		BlockedReason string `json:"blocked_reason"`
		Version       int    `json:"version"`
	}
	if err := decodeRequest(r, &request); err != nil {
		writeError(w, http.StatusBadRequest, "invalid_json")
		return
	}
	card, err := s.store.moveCard(userID, r.PathValue("cardID"), request.ToColumnID, strings.TrimSpace(request.BlockedReason), request.Version)
	if err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, http.StatusNotFound, "card_not_found")
			return
		}
		if errors.Is(err, errConflict) {
			writeError(w, http.StatusConflict, "version_conflict")
			return
		}
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, card)
}

func (s *Server) handleDeleteCard(w http.ResponseWriter, r *http.Request) {
	userID, ok := s.auth.userID(r)
	if !ok {
		writeError(w, http.StatusUnauthorized, "missing_access_token")
		return
	}
	if err := s.store.deleteCard(userID, r.PathValue("cardID")); err != nil {
		if errors.Is(err, errNotFound) {
			writeError(w, http.StatusNotFound, "card_not_found")
			return
		}
		writeError(w, http.StatusForbidden, "forbidden")
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

var errNotFound = errors.New("not found")
var errConflict = errors.New("version conflict")

func (s *postgresStore) listProjects(userID string) ([]Project, error) {
	rows, err := s.db.Query(
		`SELECT p.id, p.workspace_id, p.name, p.description, p.status, p.created_at, p.updated_at
		FROM project_dashboard_projects p
		JOIN project_dashboard_workspaces w ON w.id = p.workspace_id
		WHERE w.user_id = $1
		ORDER BY p.created_at`,
		userID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	projects := []Project{}
	for rows.Next() {
		var project Project
		if err := rows.Scan(&project.ID, &project.WorkspaceID, &project.Name, &project.Description, &project.Status, &project.CreatedAt, &project.UpdatedAt); err != nil {
			return nil, err
		}
		projects = append(projects, project)
	}
	return projects, rows.Err()
}

func (s *postgresStore) createProject(userID, name, description string) (Project, error) {
	now := time.Now().UTC()
	project := Project{
		ID:          newID("prj"),
		Name:        name,
		Description: description,
		Status:      "active",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	board := Board{
		ID:        newID("brd"),
		ProjectID: project.ID,
	}

	tx, err := s.db.Begin()
	if err != nil {
		return Project{}, err
	}
	defer tx.Rollback()

	workspaceID, err := postgresWorkspaceID(tx, userID)
	if err != nil {
		return Project{}, err
	}
	project.WorkspaceID = workspaceID

	if _, err := tx.Exec(
		`INSERT INTO project_dashboard_projects (id, workspace_id, name, description, status, created_at, updated_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7)`,
		project.ID,
		project.WorkspaceID,
		project.Name,
		project.Description,
		project.Status,
		project.CreatedAt,
		project.UpdatedAt,
	); err != nil {
		return Project{}, err
	}
	if _, err := tx.Exec(`INSERT INTO project_dashboard_boards (id, project_id) VALUES ($1, $2)`, board.ID, board.ProjectID); err != nil {
		return Project{}, err
	}
	for _, column := range defaultColumns(board.ID) {
		if _, err := tx.Exec(
			`INSERT INTO project_dashboard_columns (id, board_id, name, type, sort_order) VALUES ($1, $2, $3, $4, $5)`,
			column.ID,
			column.BoardID,
			column.Name,
			column.Type,
			column.SortOrder,
		); err != nil {
			return Project{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return Project{}, err
	}
	return project, nil
}

func (s *postgresStore) archiveProject(userID, projectID string) (Project, error) {
	project, err := s.projectForUser(userID, projectID)
	if err != nil {
		return Project{}, err
	}
	project.Status = "archived"
	project.UpdatedAt = time.Now().UTC()
	_, err = s.db.Exec(
		`UPDATE project_dashboard_projects SET status = $1, updated_at = $2 WHERE id = $3`,
		project.Status,
		project.UpdatedAt,
		project.ID,
	)
	if err != nil {
		return Project{}, err
	}
	return project, nil
}

func postgresWorkspaceID(tx *sql.Tx, userID string) (string, error) {
	var workspaceID string
	err := tx.QueryRow(`SELECT id FROM project_dashboard_workspaces WHERE user_id = $1`, userID).Scan(&workspaceID)
	if err == nil {
		return workspaceID, nil
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	workspaceID = newID("wks")
	_, err = tx.Exec(`INSERT INTO project_dashboard_workspaces (id, user_id) VALUES ($1, $2)`, workspaceID, userID)
	return workspaceID, err
}

func (s *postgresStore) boardSnapshot(userID, projectID string) (map[string]any, error) {
	var project Project
	var board Board
	err := s.db.QueryRow(
		`SELECT p.id, p.workspace_id, p.name, p.description, p.status, p.created_at, p.updated_at, b.id, b.project_id
		FROM project_dashboard_projects p
		JOIN project_dashboard_workspaces w ON w.id = p.workspace_id
		JOIN project_dashboard_boards b ON b.project_id = p.id
		WHERE p.id = $1 AND w.user_id = $2`,
		projectID,
		userID,
	).Scan(
		&project.ID,
		&project.WorkspaceID,
		&project.Name,
		&project.Description,
		&project.Status,
		&project.CreatedAt,
		&project.UpdatedAt,
		&board.ID,
		&board.ProjectID,
	)
	if errors.Is(err, sql.ErrNoRows) {
		if s.projectExists(projectID) {
			return nil, errors.New("forbidden")
		}
		return nil, errNotFound
	}
	if err != nil {
		return nil, err
	}
	columns, err := s.columnsByBoardID(board.ID)
	if err != nil {
		return nil, err
	}
	cards, err := s.cardsByBoardID(board.ID)
	if err != nil {
		return nil, err
	}
	return map[string]any{
		"project": project,
		"board":   board,
		"columns": columns,
		"cards":   cards,
		"labels":  []any{},
		"members": []any{},
	}, nil
}

func (s *postgresStore) projectExists(projectID string) bool {
	var exists bool
	err := s.db.QueryRow(`SELECT EXISTS (SELECT 1 FROM project_dashboard_projects WHERE id = $1)`, projectID).Scan(&exists)
	return err == nil && exists
}

func (s *postgresStore) projectForUser(userID, projectID string) (Project, error) {
	var project Project
	err := s.db.QueryRow(
		`SELECT p.id, p.workspace_id, p.name, p.description, p.status, p.created_at, p.updated_at
		FROM project_dashboard_projects p
		JOIN project_dashboard_workspaces w ON w.id = p.workspace_id
		WHERE p.id = $1 AND w.user_id = $2`,
		projectID,
		userID,
	).Scan(&project.ID, &project.WorkspaceID, &project.Name, &project.Description, &project.Status, &project.CreatedAt, &project.UpdatedAt)
	if errors.Is(err, sql.ErrNoRows) {
		if s.projectExists(projectID) {
			return Project{}, errors.New("forbidden")
		}
		return Project{}, errNotFound
	}
	return project, err
}

func (s *postgresStore) columnsByBoardID(boardID string) ([]Column, error) {
	rows, err := s.db.Query(`SELECT id, board_id, name, type, sort_order FROM project_dashboard_columns WHERE board_id = $1 ORDER BY sort_order`, boardID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	columns := []Column{}
	for rows.Next() {
		var column Column
		if err := rows.Scan(&column.ID, &column.BoardID, &column.Name, &column.Type, &column.SortOrder); err != nil {
			return nil, err
		}
		columns = append(columns, column)
	}
	return columns, rows.Err()
}

func (s *postgresStore) cardsByBoardID(boardID string) ([]Card, error) {
	rows, err := s.db.Query(
		`SELECT id, project_id, board_id, column_id, title, description, category, assignee_id, priority, tags, due_date, blocked_reason, sort_order, version, completed_at
		FROM project_dashboard_cards WHERE board_id = $1 ORDER BY sort_order`,
		boardID,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()

	cards := []Card{}
	for rows.Next() {
		var card Card
		var completedAt sql.NullTime
		var tags []byte
		if err := rows.Scan(
			&card.ID,
			&card.ProjectID,
			&card.BoardID,
			&card.ColumnID,
			&card.Title,
			&card.Description,
			&card.Category,
			&card.AssigneeID,
			&card.Priority,
			&tags,
			&card.DueDate,
			&card.BlockedReason,
			&card.SortOrder,
			&card.Version,
			&completedAt,
		); err != nil {
			return nil, err
		}
		if completedAt.Valid {
			card.CompletedAt = &completedAt.Time
		}
		if err := json.Unmarshal(tags, &card.Tags); err != nil {
			return nil, err
		}
		cards = append(cards, card)
	}
	return cards, rows.Err()
}

func (s *postgresStore) createCard(userID string, input CardMutation) (Card, error) {
	if input.Title == "" {
		return Card{}, errors.New("missing_title")
	}
	board, err := s.boardForProject(userID, input.ProjectID)
	if err != nil {
		return Card{}, err
	}
	column, err := s.columnByID(board.ID, input.ColumnID)
	if err != nil {
		return Card{}, errors.New("invalid_column")
	}
	if column.Type == "blocked" && input.BlockedReason == "" {
		return Card{}, errors.New("missing_blocked_reason")
	}
	completedAt := (*time.Time)(nil)
	if column.Type == "done" {
		now := time.Now().UTC()
		completedAt = &now
	}
	tags, err := json.Marshal(normalizeTags(input.Tags))
	if err != nil {
		return Card{}, err
	}
	card := Card{
		ID:            newID("crd"),
		ProjectID:     input.ProjectID,
		BoardID:       board.ID,
		ColumnID:      input.ColumnID,
		Title:         input.Title,
		Description:   input.Description,
		Category:      cardCategoryOrDefault(input.Category),
		AssigneeID:    input.AssigneeID,
		Priority:      cardPriorityOrDefault(input.Priority),
		Tags:          normalizeTags(input.Tags),
		DueDate:       input.DueDate,
		BlockedReason: input.BlockedReason,
		SortOrder:     s.nextCardSortOrder(input.ColumnID),
		Version:       1,
		CompletedAt:   completedAt,
	}
	_, err = s.db.Exec(
		`INSERT INTO project_dashboard_cards
		(id, project_id, board_id, column_id, title, description, category, assignee_id, priority, tags, due_date, blocked_reason, sort_order, version, completed_at)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10::jsonb, $11, $12, $13, $14, $15)`,
		card.ID,
		card.ProjectID,
		card.BoardID,
		card.ColumnID,
		card.Title,
		card.Description,
		card.Category,
		card.AssigneeID,
		card.Priority,
		string(tags),
		card.DueDate,
		card.BlockedReason,
		card.SortOrder,
		card.Version,
		card.CompletedAt,
	)
	if err != nil {
		return Card{}, err
	}
	return card, nil
}

func (s *postgresStore) updateCard(userID, cardID string, input CardMutation) (Card, error) {
	card, err := s.cardForUser(userID, cardID)
	if err != nil {
		return Card{}, err
	}
	if card.Version != input.Version {
		return Card{}, errConflict
	}
	if input.Title == "" {
		return Card{}, errors.New("missing_title")
	}
	column, err := s.columnByID(card.BoardID, input.ColumnID)
	if err != nil {
		return Card{}, err
	}
	if column.Type == "blocked" && input.BlockedReason == "" {
		return Card{}, errors.New("missing_blocked_reason")
	}
	card.ColumnID = input.ColumnID
	card.Title = input.Title
	card.Description = input.Description
	card.Category = cardCategoryOrDefault(input.Category)
	card.AssigneeID = input.AssigneeID
	card.Priority = cardPriorityOrDefault(input.Priority)
	card.Tags = normalizeTags(input.Tags)
	card.DueDate = input.DueDate
	card.BlockedReason = input.BlockedReason
	card.SortOrder = s.nextCardSortOrder(input.ColumnID)
	card.Version++
	if column.Type == "done" {
		now := time.Now().UTC()
		card.CompletedAt = &now
	} else {
		card.CompletedAt = nil
	}
	tags, err := json.Marshal(card.Tags)
	if err != nil {
		return Card{}, err
	}
	_, err = s.db.Exec(
		`UPDATE project_dashboard_cards
		SET column_id = $1, title = $2, description = $3, category = $4, assignee_id = $5, priority = $6, tags = $7::jsonb,
			due_date = $8, blocked_reason = $9, sort_order = $10, version = $11, completed_at = $12
		WHERE id = $13`,
		card.ColumnID,
		card.Title,
		card.Description,
		card.Category,
		card.AssigneeID,
		card.Priority,
		string(tags),
		card.DueDate,
		card.BlockedReason,
		card.SortOrder,
		card.Version,
		card.CompletedAt,
		card.ID,
	)
	if err != nil {
		return Card{}, err
	}
	return card, nil
}

func (s *postgresStore) moveCard(userID, cardID, toColumnID, blockedReason string, version int) (Card, error) {
	card, err := s.cardForUser(userID, cardID)
	if err != nil {
		return Card{}, err
	}
	if card.Version != version {
		return Card{}, errConflict
	}
	toColumn, err := s.columnByID(card.BoardID, toColumnID)
	if err != nil {
		return Card{}, err
	}
	if toColumn.Type == "blocked" && blockedReason == "" {
		return Card{}, errors.New("missing_blocked_reason")
	}
	card.ColumnID = toColumnID
	card.BlockedReason = blockedReason
	card.SortOrder = s.nextCardSortOrder(toColumnID)
	card.Version++
	if toColumn.Type == "done" {
		now := time.Now().UTC()
		card.CompletedAt = &now
	} else {
		card.CompletedAt = nil
	}
	_, err = s.db.Exec(
		`UPDATE project_dashboard_cards
		SET column_id = $1, blocked_reason = $2, sort_order = $3, version = $4, completed_at = $5
		WHERE id = $6`,
		card.ColumnID,
		card.BlockedReason,
		card.SortOrder,
		card.Version,
		card.CompletedAt,
		card.ID,
	)
	if err != nil {
		return Card{}, err
	}
	return card, nil
}

func (s *postgresStore) deleteCard(userID, cardID string) error {
	if _, err := s.cardForUser(userID, cardID); err != nil {
		return err
	}
	result, err := s.db.Exec(`DELETE FROM project_dashboard_cards WHERE id = $1`, cardID)
	if err != nil {
		return err
	}
	rowsAffected, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rowsAffected == 0 {
		return errNotFound
	}
	return nil
}

func (s *postgresStore) boardForProject(userID, projectID string) (Board, error) {
	var board Board
	err := s.db.QueryRow(
		`SELECT b.id, b.project_id
		FROM project_dashboard_boards b
		JOIN project_dashboard_projects p ON p.id = b.project_id
		JOIN project_dashboard_workspaces w ON w.id = p.workspace_id
		WHERE p.id = $1 AND w.user_id = $2`,
		projectID,
		userID,
	).Scan(&board.ID, &board.ProjectID)
	if errors.Is(err, sql.ErrNoRows) {
		if s.projectExists(projectID) {
			return Board{}, errors.New("forbidden")
		}
		return Board{}, errNotFound
	}
	return board, err
}

func (s *postgresStore) columnBelongsToBoard(boardID, columnID string) bool {
	var exists bool
	err := s.db.QueryRow(
		`SELECT EXISTS (SELECT 1 FROM project_dashboard_columns WHERE board_id = $1 AND id = $2)`,
		boardID,
		columnID,
	).Scan(&exists)
	return err == nil && exists
}

func (s *postgresStore) nextCardSortOrder(columnID string) int {
	var maxSortOrder sql.NullInt64
	err := s.db.QueryRow(`SELECT MAX(sort_order) FROM project_dashboard_cards WHERE column_id = $1`, columnID).Scan(&maxSortOrder)
	if err != nil || !maxSortOrder.Valid {
		return 1000
	}
	return int(maxSortOrder.Int64) + 1000
}

func (s *postgresStore) cardForUser(userID, cardID string) (Card, error) {
	var card Card
	var completedAt sql.NullTime
	var tags []byte
	err := s.db.QueryRow(
		`SELECT c.id, c.project_id, c.board_id, c.column_id, c.title, c.description, c.category, c.assignee_id, c.priority, c.tags, c.due_date,
			c.blocked_reason, c.sort_order, c.version, c.completed_at
		FROM project_dashboard_cards c
		JOIN project_dashboard_projects p ON p.id = c.project_id
		JOIN project_dashboard_workspaces w ON w.id = p.workspace_id
		WHERE c.id = $1 AND w.user_id = $2`,
		cardID,
		userID,
	).Scan(
		&card.ID,
		&card.ProjectID,
		&card.BoardID,
		&card.ColumnID,
		&card.Title,
		&card.Description,
		&card.Category,
		&card.AssigneeID,
		&card.Priority,
		&tags,
		&card.DueDate,
		&card.BlockedReason,
		&card.SortOrder,
		&card.Version,
		&completedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return Card{}, errNotFound
	}
	if err != nil {
		return Card{}, err
	}
	if completedAt.Valid {
		card.CompletedAt = &completedAt.Time
	}
	if err := json.Unmarshal(tags, &card.Tags); err != nil {
		return Card{}, err
	}
	return card, nil
}

func (s *postgresStore) columnByID(boardID, columnID string) (Column, error) {
	var column Column
	err := s.db.QueryRow(
		`SELECT id, board_id, name, type, sort_order FROM project_dashboard_columns WHERE board_id = $1 AND id = $2`,
		boardID,
		columnID,
	).Scan(&column.ID, &column.BoardID, &column.Name, &column.Type, &column.SortOrder)
	if errors.Is(err, sql.ErrNoRows) {
		return Column{}, errors.New("invalid_column")
	}
	return column, err
}

func (s *memoryStore) listProjects(userID string) ([]Project, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	workspaceID := s.workspaceIDByUserID[userID]
	projects := []Project{}
	for _, project := range s.projectsByID {
		if project.WorkspaceID == workspaceID {
			projects = append(projects, project)
		}
	}
	sortProjectsByCreatedAt(projects)
	return projects, nil
}

func (s *memoryStore) createProject(userID, name, description string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	workspaceID := s.workspaceIDByUserID[userID]
	if workspaceID == "" {
		workspaceID = newID("wks")
		s.workspaceIDByUserID[userID] = workspaceID
	}
	now := time.Now().UTC()
	project := Project{
		ID:          newID("prj"),
		WorkspaceID: workspaceID,
		Name:        name,
		Description: description,
		Status:      "active",
		CreatedAt:   now,
		UpdatedAt:   now,
	}
	board := Board{
		ID:        newID("brd"),
		ProjectID: project.ID,
	}
	s.projectsByID[project.ID] = project
	s.boardsByProjectID[project.ID] = board
	s.columnsByBoardID[board.ID] = defaultColumns(board.ID)
	return project, nil
}

func (s *memoryStore) archiveProject(userID, projectID string) (Project, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	project, ok := s.projectsByID[projectID]
	if !ok {
		return Project{}, errNotFound
	}
	if s.workspaceIDByUserID[userID] != project.WorkspaceID {
		return Project{}, errors.New("forbidden")
	}
	project.Status = "archived"
	project.UpdatedAt = time.Now().UTC()
	s.projectsByID[project.ID] = project
	return project, nil
}

func (s *memoryStore) boardSnapshot(userID, projectID string) (map[string]any, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()

	project, ok := s.projectsByID[projectID]
	if !ok {
		return nil, errNotFound
	}
	if s.workspaceIDByUserID[userID] != project.WorkspaceID {
		return nil, errors.New("forbidden")
	}
	board := s.boardsByProjectID[projectID]
	cards := make([]Card, 0)
	for _, card := range s.cardsByID {
		if card.BoardID == board.ID {
			cards = append(cards, card)
		}
	}
	return map[string]any{
		"project": project,
		"board":   board,
		"columns": s.columnsByBoardID[board.ID],
		"cards":   cards,
		"labels":  []any{},
		"members": []any{},
	}, nil
}

func (s *memoryStore) createCard(userID string, input CardMutation) (Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if input.Title == "" {
		return Card{}, errors.New("missing_title")
	}
	project, ok := s.projectsByID[input.ProjectID]
	if !ok {
		return Card{}, errNotFound
	}
	if s.workspaceIDByUserID[userID] != project.WorkspaceID {
		return Card{}, errors.New("forbidden")
	}
	board := s.boardsByProjectID[input.ProjectID]
	column, ok := columnByID(s.columnsByBoardID[board.ID], input.ColumnID)
	if !ok {
		return Card{}, errors.New("invalid_column")
	}
	if column.Type == "blocked" && input.BlockedReason == "" {
		return Card{}, errors.New("missing_blocked_reason")
	}
	completedAt := (*time.Time)(nil)
	if column.Type == "done" {
		now := time.Now().UTC()
		completedAt = &now
	}
	card := Card{
		ID:            newID("crd"),
		ProjectID:     input.ProjectID,
		BoardID:       board.ID,
		ColumnID:      input.ColumnID,
		Title:         input.Title,
		Description:   input.Description,
		Category:      cardCategoryOrDefault(input.Category),
		AssigneeID:    input.AssigneeID,
		Priority:      cardPriorityOrDefault(input.Priority),
		Tags:          normalizeTags(input.Tags),
		DueDate:       input.DueDate,
		BlockedReason: input.BlockedReason,
		SortOrder:     nextCardSortOrder(s.cardsByID, input.ColumnID),
		Version:       1,
		CompletedAt:   completedAt,
	}
	s.cardsByID[card.ID] = card
	return card, nil
}

func (s *memoryStore) updateCard(userID, cardID string, input CardMutation) (Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	card, ok := s.cardsByID[cardID]
	if !ok {
		return Card{}, errNotFound
	}
	project := s.projectsByID[card.ProjectID]
	if s.workspaceIDByUserID[userID] != project.WorkspaceID {
		return Card{}, errors.New("forbidden")
	}
	if card.Version != input.Version {
		return Card{}, errConflict
	}
	if input.Title == "" {
		return Card{}, errors.New("missing_title")
	}
	board := s.boardsByProjectID[card.ProjectID]
	column, ok := columnByID(s.columnsByBoardID[board.ID], input.ColumnID)
	if !ok {
		return Card{}, errors.New("invalid_column")
	}
	if column.Type == "blocked" && input.BlockedReason == "" {
		return Card{}, errors.New("missing_blocked_reason")
	}
	card.ColumnID = input.ColumnID
	card.Title = input.Title
	card.Description = input.Description
	card.Category = cardCategoryOrDefault(input.Category)
	card.AssigneeID = input.AssigneeID
	card.Priority = cardPriorityOrDefault(input.Priority)
	card.Tags = normalizeTags(input.Tags)
	card.DueDate = input.DueDate
	card.BlockedReason = input.BlockedReason
	card.SortOrder = nextCardSortOrder(s.cardsByID, input.ColumnID)
	card.Version++
	if column.Type == "done" {
		now := time.Now().UTC()
		card.CompletedAt = &now
	} else {
		card.CompletedAt = nil
	}
	s.cardsByID[card.ID] = card
	return card, nil
}

func (s *memoryStore) moveCard(userID, cardID, toColumnID, blockedReason string, version int) (Card, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	card, ok := s.cardsByID[cardID]
	if !ok {
		return Card{}, errNotFound
	}
	project := s.projectsByID[card.ProjectID]
	if s.workspaceIDByUserID[userID] != project.WorkspaceID {
		return Card{}, errors.New("forbidden")
	}
	if card.Version != version {
		return Card{}, errConflict
	}
	board := s.boardsByProjectID[card.ProjectID]
	toColumn, ok := columnByID(s.columnsByBoardID[board.ID], toColumnID)
	if !ok {
		return Card{}, errors.New("invalid_column")
	}
	if toColumn.Type == "blocked" && blockedReason == "" {
		return Card{}, errors.New("missing_blocked_reason")
	}
	card.ColumnID = toColumnID
	card.BlockedReason = blockedReason
	card.SortOrder = nextCardSortOrder(s.cardsByID, toColumnID)
	card.Version++
	if toColumn.Type == "done" {
		now := time.Now().UTC()
		card.CompletedAt = &now
	} else {
		card.CompletedAt = nil
	}
	s.cardsByID[card.ID] = card
	return card, nil
}

func (s *memoryStore) deleteCard(userID, cardID string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	card, ok := s.cardsByID[cardID]
	if !ok {
		return errNotFound
	}
	project := s.projectsByID[card.ProjectID]
	if s.workspaceIDByUserID[userID] != project.WorkspaceID {
		return errors.New("forbidden")
	}
	delete(s.cardsByID, cardID)
	return nil
}

func sortProjectsByCreatedAt(projects []Project) {
	sort.Slice(projects, func(i, j int) bool {
		return projects[i].CreatedAt.Before(projects[j].CreatedAt)
	})
}

func normalizeTags(tags []string) []string {
	normalized := make([]string, 0, len(tags))
	seen := map[string]bool{}
	for _, tag := range tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		seen[tag] = true
		normalized = append(normalized, tag)
	}
	return normalized
}

func cardCategoryOrDefault(category string) string {
	switch category {
	case "requirement", "bug", "optimization", "task", "ops":
		return category
	default:
		return "task"
	}
}

func cardPriorityOrDefault(priority string) string {
	switch priority {
	case "urgent", "high", "medium", "low":
		return priority
	default:
		return "medium"
	}
}

func defaultColumns(boardID string) []Column {
	names := []struct {
		name string
		typ  string
	}{
		{"收集箱", "inbox"},
		{"本周", "week"},
		{"进行中", "doing"},
		{"阻塞", "blocked"},
		{"已完成", "done"},
	}
	columns := make([]Column, 0, len(names))
	for index, column := range names {
		columns = append(columns, Column{
			ID:        newID("col"),
			BoardID:   boardID,
			Name:      column.name,
			Type:      column.typ,
			SortOrder: (index + 1) * 1000,
		})
	}
	return columns
}

func columnBelongsToBoard(columns []Column, columnID string) bool {
	_, ok := columnByID(columns, columnID)
	return ok
}

func columnByID(columns []Column, columnID string) (Column, bool) {
	for _, column := range columns {
		if column.ID == columnID {
			return column, true
		}
	}
	return Column{}, false
}

func nextCardSortOrder(cards map[string]Card, columnID string) int {
	maxSortOrder := 0
	for _, card := range cards {
		if card.ColumnID == columnID && card.SortOrder > maxSortOrder {
			maxSortOrder = card.SortOrder
		}
	}
	return maxSortOrder + 1000
}

func (unsignedTestAuthenticator) userID(r *http.Request) (string, bool) {
	token := bearerToken(r.Header.Get("Authorization"))
	if token == "" {
		return "", false
	}
	parts := strings.Split(token, ".")
	if len(parts) < 2 {
		return "", false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", false
	}
	var claims struct {
		Subject string `json:"sub"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", false
	}
	return claims.Subject, claims.Subject != ""
}

func (a jwksAuthenticator) userID(r *http.Request) (string, bool) {
	token := bearerToken(r.Header.Get("Authorization"))
	if token == "" {
		return "", false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return "", false
	}
	header, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return "", false
	}
	var claimsHeader struct {
		Algorithm string `json:"alg"`
		KeyID     string `json:"kid"`
	}
	if err := json.Unmarshal(header, &claimsHeader); err != nil {
		return "", false
	}
	if claimsHeader.Algorithm != "RS256" || claimsHeader.KeyID == "" {
		return "", false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return "", false
	}
	var claims struct {
		Issuer    string `json:"iss"`
		Subject   string `json:"sub"`
		Audience  string `json:"aud"`
		ExpiresAt int64  `json:"exp"`
	}
	if err := json.Unmarshal(payload, &claims); err != nil {
		return "", false
	}
	if claims.Issuer != a.config.Issuer || claims.Audience != a.config.Audience || claims.Subject == "" {
		return "", false
	}
	if time.Now().Unix() >= claims.ExpiresAt {
		return "", false
	}
	publicKey, ok := a.publicKey(claimsHeader.KeyID)
	if !ok {
		return "", false
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", false
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(publicKey, crypto.SHA256, digest[:], signature); err != nil {
		return "", false
	}
	return claims.Subject, true
}

func (a jwksAuthenticator) publicKey(keyID string) (*rsa.PublicKey, bool) {
	response, err := http.Get(a.config.JWKSURL)
	if err != nil {
		return nil, false
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, false
	}
	var jwks struct {
		Keys []struct {
			KeyType   string `json:"kty"`
			KeyID     string `json:"kid"`
			Algorithm string `json:"alg"`
			Modulus   string `json:"n"`
			Exponent  string `json:"e"`
		} `json:"keys"`
	}
	if err := json.NewDecoder(response.Body).Decode(&jwks); err != nil {
		return nil, false
	}
	for _, key := range jwks.Keys {
		if key.KeyID != keyID || key.KeyType != "RSA" || key.Algorithm != "RS256" {
			continue
		}
		modulus, err := base64.RawURLEncoding.DecodeString(key.Modulus)
		if err != nil {
			return nil, false
		}
		exponent, err := base64.RawURLEncoding.DecodeString(key.Exponent)
		if err != nil {
			return nil, false
		}
		return &rsa.PublicKey{
			N: new(big.Int).SetBytes(modulus),
			E: int(new(big.Int).SetBytes(exponent).Int64()),
		}, true
	}
	return nil, false
}

func bearerToken(header string) string {
	if header == "" {
		return ""
	}
	parts := strings.SplitN(header, " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return ""
	}
	return strings.TrimSpace(parts[1])
}

func decodeRequest(r *http.Request, target any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(r.Body)
	decoder.DisallowUnknownFields()
	return decoder.Decode(target)
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeError(w http.ResponseWriter, status int, code string) {
	writeJSON(w, status, map[string]string{"error": code})
}

func newID(prefix string) string {
	buffer := make([]byte, 12)
	if _, err := rand.Read(buffer); err != nil {
		panic(err)
	}
	return prefix + "_" + hex.EncodeToString(buffer)
}
