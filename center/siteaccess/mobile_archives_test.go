package siteaccess

import (
	"bytes"
	"net/http"
	"os"
	"path/filepath"
	"testing"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/gin-gonic/gin"
)

func TestMobileArchivesOnlyReadMatchingCurrentAttachments(t *testing.T) {
	s, _, actor := fixture(t)
	actor.Channel, actor.GrantID = "mobile", "grant-2"
	root := t.TempDir()
	s.ArchiveDataDir = root
	if err := s.db.AutoMigrate(models.ArchiveTables()...); err != nil {
		t.Fatal(err)
	}
	const storageKey = "641d2ab0-c834-4d20-8b26-a32207c08fcb"
	content := []byte("%PDF-1.4\nmock archive attachment")
	for _, entry := range []interface{}{
		&models.ArchiveRecord{ID: 11, Category: "inspection", Title: "Inspection fixture", State: "archived"},
		&models.ArchiveRecord{ID: 12, Category: "training", Title: "Deleted fixture", State: "archived", Deleted: true},
		&models.ArchiveDocument{ID: 5, ArchiveID: 11, Kind: "pdf", Title: "Inspection", CurrentVersionID: 7},
		&models.ArchiveDocumentVersion{ID: 7, DocumentID: 5, Sequence: 1, BlobID: 8},
		&models.ArchiveBlob{ID: 8, ArchiveID: 11, DocumentID: 5, StorageKey: storageKey, Name: "inspection.pdf",
			ContentType: "application/pdf", Kind: "pdf", Size: int64(len(content))},
	} {
		if err := s.db.Create(entry).Error; err != nil {
			t.Fatal(err)
		}
	}
	objects := filepath.Join(root, "objects")
	if err := os.Mkdir(objects, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(objects, storageKey), content, 0600); err != nil {
		t.Fatal(err)
	}
	router := gin.New()
	s.Register(router, nil)
	get := func(path string, status int) []byte {
		req := newRequest(t, s, actor, http.MethodGet, prefix+"/machine/mobile/archives/"+path, "", "")
		return serve(t, router, req, status)
	}
	get("inspection", http.StatusForbidden)
	if err := s.db.Create(&models.RoleOperation{RoleName: managedRole, Operation: "/archives"}).Error; err != nil {
		t.Fatal(err)
	}
	get("other", http.StatusNotFound)
	get("inspection?limit=101", http.StatusBadRequest)
	for _, category := range []string{"training", "incident"} {
		if !bytes.Contains(get(category, http.StatusOK), []byte(`"total":0`)) {
			t.Fatal("non-empty or missing total")
		}
	}
	list := get("inspection?page=1&limit=20", http.StatusOK)
	if !bytes.Contains(list, []byte("Inspection fixture")) || bytes.Contains(list, []byte("documents")) {
		t.Fatalf("unexpected archive list: %s", list)
	}
	if !bytes.Contains(get("inspection/11", http.StatusOK), []byte("inspection.pdf")) {
		t.Fatal("missing file")
	}
	get("training/11", http.StatusNotFound)
	get("training/12", http.StatusNotFound)
	get("inspection/11/files/9", http.StatusNotFound)
	if file := get("inspection/11/files/8", http.StatusOK); !bytes.Equal(file, content) {
		t.Fatal("attachment bytes differ")
	}
	if err := s.db.Model(&models.ArchiveBlob{}).Where("id = ?", 8).Update("staged", true).Error; err != nil {
		t.Fatal(err)
	}
	get("inspection/11/files/8", http.StatusNotFound)
	if bytes.Contains(get("inspection/11", http.StatusOK), []byte("inspection.pdf")) {
		t.Fatal("staged file exposed")
	}
	actor.GrantID = "nonexistent"
	get("inspection/11/files/8", http.StatusForbidden)
}
