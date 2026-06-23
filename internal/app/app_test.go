package app

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestAuthenticatedUserCanCreateProjectWithDefaultBoard(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(NewServer())
	defer server.Close()

	createResponse := postJSON(t, server.URL+"/api/projects", map[string]string{
		"name":        "Launch Project Dashboard",
		"description": "Build the 1.0 board experience",
	}, tokenForUser("usr_owner"))
	if createResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d, want %d", createResponse.StatusCode, http.StatusCreated)
	}
	var createPayload struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	}
	decodeJSON(t, createResponse, &createPayload)
	if createPayload.ID == "" {
		t.Fatal("project id was empty")
	}
	if createPayload.Name != "Launch Project Dashboard" {
		t.Fatalf("project name = %q, want Launch Project Dashboard", createPayload.Name)
	}

	boardRequest, err := http.NewRequest(http.MethodGet, server.URL+"/api/projects/"+createPayload.ID+"/board", nil)
	if err != nil {
		t.Fatal(err)
	}
	boardRequest.Header.Set("Authorization", "Bearer "+tokenForUser("usr_owner"))
	boardResponse, err := http.DefaultClient.Do(boardRequest)
	if err != nil {
		t.Fatal(err)
	}
	defer boardResponse.Body.Close()
	if boardResponse.StatusCode != http.StatusOK {
		t.Fatalf("board status = %d, want %d", boardResponse.StatusCode, http.StatusOK)
	}

	var boardPayload struct {
		Project struct {
			ID string `json:"id"`
		} `json:"project"`
		Columns []struct {
			ID   string `json:"id"`
			Name string `json:"name"`
			Type string `json:"type"`
		} `json:"columns"`
		Cards []any `json:"cards"`
	}
	decodeJSON(t, boardResponse, &boardPayload)
	if boardPayload.Project.ID != createPayload.ID {
		t.Fatalf("board project id = %q, want %q", boardPayload.Project.ID, createPayload.ID)
	}
	gotColumns := make([]string, 0, len(boardPayload.Columns))
	for _, column := range boardPayload.Columns {
		gotColumns = append(gotColumns, column.Name)
	}
	wantColumns := []string{"收集箱", "本周", "进行中", "阻塞", "已完成"}
	if len(gotColumns) != len(wantColumns) {
		t.Fatalf("columns = %v, want %v", gotColumns, wantColumns)
	}
	for i := range wantColumns {
		if gotColumns[i] != wantColumns[i] {
			t.Fatalf("columns = %v, want %v", gotColumns, wantColumns)
		}
	}
	if len(boardPayload.Cards) != 0 {
		t.Fatalf("new board cards = %d, want 0", len(boardPayload.Cards))
	}
}

func TestProjectBoardCanBeReadAfterServerRestarts(t *testing.T) {
	databaseURL := testDatabaseURL(t)

	firstHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	firstServer := httptest.NewServer(firstHandler)
	token := tokenForUser("usr_restart_project")

	createResponse := postJSON(t, firstServer.URL+"/api/projects", map[string]string{
		"name":        "Persistent Project",
		"description": "Must survive server restart",
	}, token)
	if createResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d, want %d", createResponse.StatusCode, http.StatusCreated)
	}
	var project struct {
		ID string `json:"id"`
	}
	decodeJSON(t, createResponse, &project)
	firstServer.Close()

	secondHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	secondServer := httptest.NewServer(secondHandler)
	defer secondServer.Close()

	board := fetchBoard(t, secondServer.URL, project.ID, token)
	if board.Project.ID != project.ID {
		t.Fatalf("board project id = %q, want %q", board.Project.ID, project.ID)
	}
	if len(board.Columns) != 5 {
		t.Fatalf("columns length = %d, want 5", len(board.Columns))
	}
}

func TestCardCanBeReadAfterServerRestarts(t *testing.T) {
	databaseURL := testDatabaseURL(t)

	firstHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	firstServer := httptest.NewServer(firstHandler)
	token := tokenForUser("usr_restart_card")

	projectResponse := postJSON(t, firstServer.URL+"/api/projects", map[string]string{
		"name": "Persistent Card Project",
	}, token)
	if projectResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d, want %d", projectResponse.StatusCode, http.StatusCreated)
	}
	var project struct {
		ID string `json:"id"`
	}
	decodeJSON(t, projectResponse, &project)

	board := fetchBoard(t, firstServer.URL, project.ID, token)
	inboxColumnID := columnIDByType(t, board.Columns, "inbox")
	cardResponse := postJSON(t, firstServer.URL+"/api/cards", map[string]string{
		"project_id":  project.ID,
		"column_id":   inboxColumnID,
		"title":       "Persistent card",
		"description": "Card survives restart",
	}, token)
	if cardResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create card status = %d, want %d", cardResponse.StatusCode, http.StatusCreated)
	}
	var card struct {
		ID string `json:"id"`
	}
	decodeJSON(t, cardResponse, &card)
	firstServer.Close()

	secondHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	secondServer := httptest.NewServer(secondHandler)
	defer secondServer.Close()

	restartedBoard := fetchBoard(t, secondServer.URL, project.ID, token)
	if !boardHasCard(restartedBoard, card.ID) {
		t.Fatalf("restarted board did not include card %q", card.ID)
	}
}

func TestMovedCardCanBeReadAfterServerRestarts(t *testing.T) {
	databaseURL := testDatabaseURL(t)

	firstHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	firstServer := httptest.NewServer(firstHandler)
	token := tokenForUser("usr_restart_move")

	projectResponse := postJSON(t, firstServer.URL+"/api/projects", map[string]string{"name": "Persistent Move Project"}, token)
	if projectResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d, want %d", projectResponse.StatusCode, http.StatusCreated)
	}
	var project struct {
		ID string `json:"id"`
	}
	decodeJSON(t, projectResponse, &project)

	board := fetchBoard(t, firstServer.URL, project.ID, token)
	inboxColumnID := columnIDByType(t, board.Columns, "inbox")
	blockedColumnID := columnIDByType(t, board.Columns, "blocked")
	cardResponse := postJSON(t, firstServer.URL+"/api/cards", map[string]string{
		"project_id": project.ID,
		"column_id":  inboxColumnID,
		"title":      "Move survives restart",
	}, token)
	if cardResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create card status = %d, want %d", cardResponse.StatusCode, http.StatusCreated)
	}
	var card struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	decodeJSON(t, cardResponse, &card)

	moveResponse := postJSON(t, firstServer.URL+"/api/cards/"+card.ID+"/move", map[string]any{
		"to_column_id":   blockedColumnID,
		"blocked_reason": "Waiting for supplier",
		"version":        card.Version,
	}, token)
	if moveResponse.StatusCode != http.StatusOK {
		t.Fatalf("move status = %d, want %d", moveResponse.StatusCode, http.StatusOK)
	}
	firstServer.Close()

	secondHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	secondServer := httptest.NewServer(secondHandler)
	defer secondServer.Close()

	restartedBoard := fetchBoard(t, secondServer.URL, project.ID, token)
	restartedCard := cardByID(t, restartedBoard, card.ID)
	if restartedCard["column_id"] != blockedColumnID {
		t.Fatalf("card column_id = %v, want %q", restartedCard["column_id"], blockedColumnID)
	}
	if restartedCard["blocked_reason"] != "Waiting for supplier" {
		t.Fatalf("blocked_reason = %v", restartedCard["blocked_reason"])
	}
	if restartedCard["version"] != float64(2) {
		t.Fatalf("version = %v, want 2", restartedCard["version"])
	}
}

func TestProjectsCanBeListedForAuthenticatedUser(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(NewServer())
	defer server.Close()
	token := tokenForUser("usr_list_projects")

	firstResponse := postJSON(t, server.URL+"/api/projects", map[string]string{"name": "First Project"}, token)
	if firstResponse.StatusCode != http.StatusCreated {
		t.Fatalf("first create project status = %d, want %d", firstResponse.StatusCode, http.StatusCreated)
	}
	firstResponse.Body.Close()
	secondResponse := postJSON(t, server.URL+"/api/projects", map[string]string{"name": "Second Project"}, token)
	if secondResponse.StatusCode != http.StatusCreated {
		t.Fatalf("second create project status = %d, want %d", secondResponse.StatusCode, http.StatusCreated)
	}
	secondResponse.Body.Close()

	request, err := http.NewRequest(http.MethodGet, server.URL+"/api/projects", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("list projects status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	var payload struct {
		Projects []struct {
			ID     string `json:"id"`
			Name   string `json:"name"`
			Status string `json:"status"`
		} `json:"projects"`
	}
	decodeJSON(t, response, &payload)
	if len(payload.Projects) != 2 {
		t.Fatalf("projects length = %d, want 2", len(payload.Projects))
	}
	if payload.Projects[0].Name != "First Project" || payload.Projects[1].Name != "Second Project" {
		t.Fatalf("projects order/name = %#v", payload.Projects)
	}
}

func TestUpdatedCardCanBeReadAfterServerRestarts(t *testing.T) {
	databaseURL := testDatabaseURL(t)

	firstHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	firstServer := httptest.NewServer(firstHandler)
	token := tokenForUser("usr_restart_update")

	projectResponse := postJSON(t, firstServer.URL+"/api/projects", map[string]string{"name": "Persistent Update Project"}, token)
	if projectResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d, want %d", projectResponse.StatusCode, http.StatusCreated)
	}
	var project struct {
		ID string `json:"id"`
	}
	decodeJSON(t, projectResponse, &project)
	board := fetchBoard(t, firstServer.URL, project.ID, token)
	inboxColumnID := columnIDByType(t, board.Columns, "inbox")
	doingColumnID := columnIDByType(t, board.Columns, "doing")
	cardResponse := postJSON(t, firstServer.URL+"/api/cards", map[string]string{
		"project_id": project.ID,
		"column_id":  inboxColumnID,
		"title":      "Original title",
	}, token)
	if cardResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create card status = %d, want %d", cardResponse.StatusCode, http.StatusCreated)
	}
	var card struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	decodeJSON(t, cardResponse, &card)

	patchResponse := patchJSON(t, firstServer.URL+"/api/cards/"+card.ID, map[string]any{
		"title":          "Updated title",
		"description":    "Updated description",
		"column_id":      doingColumnID,
		"blocked_reason": "",
		"version":        card.Version,
	}, token)
	if patchResponse.StatusCode != http.StatusOK {
		t.Fatalf("update card status = %d, want %d", patchResponse.StatusCode, http.StatusOK)
	}
	firstServer.Close()

	secondHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	secondServer := httptest.NewServer(secondHandler)
	defer secondServer.Close()

	restartedBoard := fetchBoard(t, secondServer.URL, project.ID, token)
	restartedCard := cardByID(t, restartedBoard, card.ID)
	if restartedCard["title"] != "Updated title" {
		t.Fatalf("title = %v, want Updated title", restartedCard["title"])
	}
	if restartedCard["description"] != "Updated description" {
		t.Fatalf("description = %v, want Updated description", restartedCard["description"])
	}
	if restartedCard["column_id"] != doingColumnID {
		t.Fatalf("column_id = %v, want %q", restartedCard["column_id"], doingColumnID)
	}
	if restartedCard["version"] != float64(2) {
		t.Fatalf("version = %v, want 2", restartedCard["version"])
	}
}

func TestDeletedCardStaysDeletedAfterServerRestarts(t *testing.T) {
	databaseURL := testDatabaseURL(t)

	firstHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	firstServer := httptest.NewServer(firstHandler)
	token := tokenForUser("usr_restart_delete")

	projectResponse := postJSON(t, firstServer.URL+"/api/projects", map[string]string{"name": "Persistent Delete Project"}, token)
	if projectResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d, want %d", projectResponse.StatusCode, http.StatusCreated)
	}
	var project struct {
		ID string `json:"id"`
	}
	decodeJSON(t, projectResponse, &project)
	board := fetchBoard(t, firstServer.URL, project.ID, token)
	cardResponse := postJSON(t, firstServer.URL+"/api/cards", map[string]string{
		"project_id": project.ID,
		"column_id":  columnIDByType(t, board.Columns, "inbox"),
		"title":      "Delete me",
	}, token)
	if cardResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create card status = %d, want %d", cardResponse.StatusCode, http.StatusCreated)
	}
	var card struct {
		ID string `json:"id"`
	}
	decodeJSON(t, cardResponse, &card)

	deleteRequest, err := http.NewRequest(http.MethodDelete, firstServer.URL+"/api/cards/"+card.ID, nil)
	if err != nil {
		t.Fatal(err)
	}
	deleteRequest.Header.Set("Authorization", "Bearer "+token)
	deleteResponse, err := http.DefaultClient.Do(deleteRequest)
	if err != nil {
		t.Fatal(err)
	}
	deleteResponse.Body.Close()
	if deleteResponse.StatusCode != http.StatusNoContent {
		t.Fatalf("delete card status = %d, want %d", deleteResponse.StatusCode, http.StatusNoContent)
	}
	firstServer.Close()

	secondHandler, err := NewServerWithDatabaseURL(databaseURL)
	if err != nil {
		t.Fatal(err)
	}
	secondServer := httptest.NewServer(secondHandler)
	defer secondServer.Close()

	restartedBoard := fetchBoard(t, secondServer.URL, project.ID, token)
	if boardHasCard(restartedBoard, card.ID) {
		t.Fatalf("deleted card %q was still present", card.ID)
	}
}

func TestCardCanMoveToBlockedColumnWithReason(t *testing.T) {
	t.Parallel()

	server := httptest.NewServer(NewServer())
	defer server.Close()
	token := tokenForUser("usr_owner")

	projectResponse := postJSON(t, server.URL+"/api/projects", map[string]string{
		"name": "Client Website",
	}, token)
	if projectResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d, want %d", projectResponse.StatusCode, http.StatusCreated)
	}
	var project struct {
		ID string `json:"id"`
	}
	decodeJSON(t, projectResponse, &project)

	board := fetchBoard(t, server.URL, project.ID, token)
	inboxColumnID := columnIDByType(t, board.Columns, "inbox")
	blockedColumnID := columnIDByType(t, board.Columns, "blocked")

	cardResponse := postJSON(t, server.URL+"/api/cards", map[string]string{
		"project_id":  project.ID,
		"column_id":   inboxColumnID,
		"title":       "Confirm client copy",
		"description": "Waiting for the client to confirm final copy",
	}, token)
	if cardResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create card status = %d, want %d", cardResponse.StatusCode, http.StatusCreated)
	}
	var card struct {
		ID      string `json:"id"`
		Version int    `json:"version"`
	}
	decodeJSON(t, cardResponse, &card)
	if card.Version != 1 {
		t.Fatalf("new card version = %d, want 1", card.Version)
	}

	moveResponse := postJSON(t, server.URL+"/api/cards/"+card.ID+"/move", map[string]any{
		"to_column_id":   blockedColumnID,
		"blocked_reason": "Client has not sent approved copy",
		"version":        card.Version,
	}, token)
	if moveResponse.StatusCode != http.StatusOK {
		t.Fatalf("move status = %d, want %d", moveResponse.StatusCode, http.StatusOK)
	}
	var moved struct {
		ID            string `json:"id"`
		ColumnID      string `json:"column_id"`
		BlockedReason string `json:"blocked_reason"`
		Version       int    `json:"version"`
	}
	decodeJSON(t, moveResponse, &moved)
	if moved.ColumnID != blockedColumnID {
		t.Fatalf("moved column id = %q, want %q", moved.ColumnID, blockedColumnID)
	}
	if moved.BlockedReason != "Client has not sent approved copy" {
		t.Fatalf("blocked reason = %q", moved.BlockedReason)
	}
	if moved.Version != 2 {
		t.Fatalf("moved version = %d, want 2", moved.Version)
	}
}

func TestConfiguredAuthRejectsUnsignedToken(t *testing.T) {
	t.Parallel()

	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{"keys": []any{}})
	}))
	defer jwksServer.Close()

	server := httptest.NewServer(NewServerWithAuthConfig(AuthConfig{
		JWKSURL:  jwksServer.URL,
		Issuer:   "https://auth.yi-flow.com",
		Audience: "project-dashboard",
	}))
	defer server.Close()

	createResponse := postJSON(t, server.URL+"/api/projects", map[string]string{
		"name": "Forged Project",
	}, tokenForUser("usr_forged"))
	if createResponse.StatusCode != http.StatusUnauthorized {
		t.Fatalf("forged token create project status = %d, want %d", createResponse.StatusCode, http.StatusUnauthorized)
	}
	createResponse.Body.Close()
}

func TestConfiguredAuthAcceptsSignedToken(t *testing.T) {
	t.Parallel()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, jwksForKey("test-key", &privateKey.PublicKey))
	}))
	defer jwksServer.Close()

	server := httptest.NewServer(NewServerWithAuthConfig(AuthConfig{
		JWKSURL:  jwksServer.URL,
		Issuer:   "https://auth.yi-flow.com",
		Audience: "project-dashboard",
	}))
	defer server.Close()

	createResponse := postJSON(t, server.URL+"/api/projects", map[string]string{
		"name": "Signed Project",
	}, signedToken(t, privateKey, "test-key", "usr_signed", "https://auth.yi-flow.com", "project-dashboard", time.Now().Add(15*time.Minute)))
	if createResponse.StatusCode != http.StatusCreated {
		t.Fatalf("signed token create project status = %d, want %d", createResponse.StatusCode, http.StatusCreated)
	}
	createResponse.Body.Close()
}

func TestConfiguredAuthKeepsSameSubjectAndRejectsOtherAudience(t *testing.T) {
	t.Parallel()

	privateKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	jwksServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, jwksForKey("test-key", &privateKey.PublicKey))
	}))
	defer jwksServer.Close()

	server := httptest.NewServer(NewServerWithAuthConfig(AuthConfig{
		JWKSURL:  jwksServer.URL,
		Issuer:   "https://auth.yi-flow.com",
		Audience: "project-dashboard",
	}))
	defer server.Close()

	firstToken := signedToken(t, privateKey, "test-key", "usr_shared", "https://auth.yi-flow.com", "project-dashboard", time.Now().Add(15*time.Minute))
	createResponse := postJSON(t, server.URL+"/api/projects", map[string]string{
		"name": "Shared Identity Project",
	}, firstToken)
	if createResponse.StatusCode != http.StatusCreated {
		t.Fatalf("create project status = %d, want %d", createResponse.StatusCode, http.StatusCreated)
	}
	var project struct {
		ID string `json:"id"`
	}
	decodeJSON(t, createResponse, &project)

	refreshedToken := signedToken(t, privateKey, "test-key", "usr_shared", "https://auth.yi-flow.com", "project-dashboard", time.Now().Add(30*time.Minute))
	listRequest, err := http.NewRequest(http.MethodGet, server.URL+"/api/projects", nil)
	if err != nil {
		t.Fatal(err)
	}
	listRequest.Header.Set("Authorization", "Bearer "+refreshedToken)
	listResponse, err := http.DefaultClient.Do(listRequest)
	if err != nil {
		t.Fatal(err)
	}
	if listResponse.StatusCode != http.StatusOK {
		t.Fatalf("list projects status = %d, want %d", listResponse.StatusCode, http.StatusOK)
	}
	var listPayload struct {
		Projects []struct {
			ID string `json:"id"`
		} `json:"projects"`
	}
	decodeJSON(t, listResponse, &listPayload)
	if len(listPayload.Projects) != 1 || listPayload.Projects[0].ID != project.ID {
		t.Fatalf("projects = %#v, want only %q", listPayload.Projects, project.ID)
	}

	otherAudienceToken := signedToken(t, privateKey, "test-key", "usr_shared", "https://auth.yi-flow.com", "btc-center", time.Now().Add(15*time.Minute))
	crossAppResponse := postJSON(t, server.URL+"/api/projects", map[string]string{
		"name": "Cross App Project",
	}, otherAudienceToken)
	defer crossAppResponse.Body.Close()
	if crossAppResponse.StatusCode != http.StatusUnauthorized {
		t.Fatalf("cross app create project status = %d, want %d", crossAppResponse.StatusCode, http.StatusUnauthorized)
	}
}

type boardPayload struct {
	Project struct {
		ID string `json:"id"`
	} `json:"project"`
	Columns []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
		Type string `json:"type"`
	} `json:"columns"`
	Cards []any `json:"cards"`
}

func fetchBoard(t *testing.T, baseURL, projectID, token string) boardPayload {
	t.Helper()

	request, err := http.NewRequest(http.MethodGet, baseURL+"/api/projects/"+projectID+"/board", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer "+token)
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		t.Fatalf("board status = %d, want %d", response.StatusCode, http.StatusOK)
	}
	var payload boardPayload
	decodeJSON(t, response, &payload)
	return payload
}

func columnIDByType(t *testing.T, columns []struct {
	ID   string `json:"id"`
	Name string `json:"name"`
	Type string `json:"type"`
}, columnType string) string {
	t.Helper()

	for _, column := range columns {
		if column.Type == columnType {
			return column.ID
		}
	}
	t.Fatalf("missing column type %q", columnType)
	return ""
}

func boardHasCard(board boardPayload, cardID string) bool {
	for _, item := range board.Cards {
		card, ok := item.(map[string]any)
		if !ok {
			continue
		}
		if card["id"] == cardID {
			return true
		}
	}
	return false
}

func cardByID(t *testing.T, board boardPayload, cardID string) map[string]any {
	t.Helper()

	for _, item := range board.Cards {
		card, ok := item.(map[string]any)
		if ok && card["id"] == cardID {
			return card
		}
	}
	t.Fatalf("missing card %q", cardID)
	return nil
}

func postJSON(t *testing.T, url string, payload any, accessToken string) *http.Response {
	t.Helper()
	return requestJSON(t, http.MethodPost, url, payload, accessToken)
}

func patchJSON(t *testing.T, url string, payload any, accessToken string) *http.Response {
	t.Helper()
	return requestJSON(t, http.MethodPatch, url, payload, accessToken)
}

func requestJSON(t *testing.T, method, url string, payload any, accessToken string) *http.Response {
	t.Helper()

	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	request, err := http.NewRequest(method, url, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Content-Type", "application/json")
	if accessToken != "" {
		request.Header.Set("Authorization", "Bearer "+accessToken)
	}
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func decodeJSON(t *testing.T, response *http.Response, target any) {
	t.Helper()
	defer response.Body.Close()

	if err := json.NewDecoder(response.Body).Decode(target); err != nil {
		t.Fatal(err)
	}
}

func tokenForUser(userID string) string {
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"none","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(`{"sub":"` + userID + `","aud":"project-dashboard"}`))
	return header + "." + payload + ".test"
}

func jwksForKey(keyID string, key *rsa.PublicKey) map[string]any {
	return map[string]any{
		"keys": []map[string]string{
			{
				"kty": "RSA",
				"use": "sig",
				"kid": keyID,
				"alg": "RS256",
				"n":   base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
				"e":   base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
			},
		},
	}
}

func signedToken(t *testing.T, key *rsa.PrivateKey, keyID, subject, issuer, audience string, expiresAt time.Time) string {
	t.Helper()

	headerJSON, err := json.Marshal(map[string]string{
		"alg": "RS256",
		"typ": "JWT",
		"kid": keyID,
	})
	if err != nil {
		t.Fatal(err)
	}
	payloadJSON, err := json.Marshal(map[string]any{
		"iss": issuer,
		"sub": subject,
		"aud": audience,
		"exp": expiresAt.Unix(),
		"iat": time.Now().Unix(),
	})
	if err != nil {
		t.Fatal(err)
	}
	signingInput := base64.RawURLEncoding.EncodeToString(headerJSON) + "." + base64.RawURLEncoding.EncodeToString(payloadJSON)
	digest := sha256.Sum256([]byte(signingInput))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return signingInput + "." + base64.RawURLEncoding.EncodeToString(signature)
}

func testDatabaseURL(t *testing.T) string {
	t.Helper()

	databaseURL := os.Getenv("TEST_DATABASE_URL")
	if databaseURL == "" {
		t.Skip("set TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	return databaseURL
}
