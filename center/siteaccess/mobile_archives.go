package siteaccess

import (
	"errors"
	"mime"
	"net/http"
	"os"

	"github.com/ccfos/nightingale/v6/archives"
	"github.com/ccfos/nightingale/v6/models"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/gin-gonic/gin"
)

func (s *Service) readMobileArchives(c *gin.Context) {
	auth, err := s.requestAccess(c, "mobile")
	if err != nil {
		report(c, err)
		return
	}
	db := s.db.WithContext(c.Request.Context())
	allowed, err := auth.user.CheckPerm(nctx.NewContext(c.Request.Context(), db, true), "/archives")
	if err != nil {
		report(c, err)
		return
	}
	if !allowed {
		report(c, errForbidden)
		return
	}
	category := c.Param("category")
	switch category {
	case "inspection", "training", "incident":
	default:
		c.Status(http.StatusNotFound)
		return
	}
	id, err := recordID(c.Param("id"))
	if err != nil {
		report(c, err)
		return
	}
	svc := archives.New(db, s.ArchiveDataDir)
	c.Header("Cache-Control", "private, no-store")
	if id == 0 {
		page, limit, err := pageBounds(c)
		if err != nil {
			report(c, err)
			return
		}
		result, err := svc.List(archives.ListQuery{Category: category, Page: page, Limit: limit})
		if err != nil {
			report(c, err)
			return
		}
		list := make([]mobileArchive, 0, len(result.List))
		for _, item := range result.List {
			list = append(list, archiveView(item.ArchiveRecord))
		}
		c.Set("mobileRows", len(list))
		c.JSON(http.StatusOK, gin.H{"list": list, "total": result.Total})
		return
	}
	result, err := svc.Get(id)
	var problem *archives.Problem
	if errors.As(err, &problem) && problem.Status == http.StatusNotFound {
		c.Status(http.StatusNotFound)
		return
	}
	if err != nil {
		report(c, err)
		return
	}
	if result.Deleted || result.Category != category {
		c.Status(http.StatusNotFound)
		return
	}
	fileID, err := recordID(c.Param("file"))
	if err != nil {
		report(c, err)
		return
	}
	if fileID != 0 {
		serveMobileAttachment(c, svc, result, fileID)
		return
	}
	view := archiveView(result.ArchiveRecord)
	view.Documents = make([]mobileArchiveDocument, 0, len(result.Documents))
	for _, doc := range result.Documents {
		entry := mobileArchiveDocument{ID: doc.ID, Title: doc.Title, Kind: doc.Kind}
		if currentMobileFile(doc, result.ID) {
			entry.File = &mobileArchiveFile{ID: doc.File.ID, Name: doc.File.Name}
		}
		view.Documents = append(view.Documents, entry)
	}
	c.JSON(http.StatusOK, view)
}

type mobileArchive struct {
	ID        int64                   `json:"id"`
	Category  string                  `json:"category"`
	Title     string                  `json:"title"`
	State     string                  `json:"state"`
	Metadata  models.ArchiveJSON      `json:"metadata"`
	CreateAt  int64                   `json:"create_at"`
	Documents []mobileArchiveDocument `json:"documents,omitempty"`
}

type mobileArchiveDocument struct {
	ID    int64              `json:"id"`
	Title string             `json:"title"`
	Kind  string             `json:"kind"`
	File  *mobileArchiveFile `json:"file,omitempty"`
}

type mobileArchiveFile struct {
	ID   int64  `json:"id"`
	Name string `json:"name"`
}

func archiveView(record models.ArchiveRecord) mobileArchive {
	return mobileArchive{ID: record.ID, Category: record.Category, Title: record.Title,
		State: record.State, Metadata: record.Metadata, CreateAt: record.CreateAt}
}

func currentMobileFile(doc archives.Document, archiveID int64) bool {
	return doc.File != nil && !doc.File.Asset && !doc.File.Staged && doc.File.ArchiveID == archiveID && doc.File.DocumentID == doc.ID
}

func serveMobileAttachment(c *gin.Context, svc *archives.Service, archive *archives.Detail, id int64) {
	for _, doc := range archive.Documents {
		if !currentMobileFile(doc, archive.ID) || doc.File.ID != id {
			continue
		}
		blob, path, err := svc.Blob(id)
		if err != nil {
			report(c, err)
			return
		}
		f, err := os.Open(path)
		if errors.Is(err, os.ErrNotExist) {
			c.Status(http.StatusNotFound)
			return
		}
		if err != nil {
			report(c, err)
			return
		}
		defer f.Close()
		info, err := f.Stat()
		if err != nil || !info.Mode().IsRegular() || info.Size() != blob.Size || info.Size() > archives.MaxFileBytes {
			c.Status(http.StatusServiceUnavailable)
			return
		}
		c.Header("Content-Type", blob.ContentType)
		c.Header("Content-Disposition", mime.FormatMediaType("inline", map[string]string{"filename": blob.Name}))
		c.Header("X-Content-Type-Options", "nosniff")
		http.ServeContent(c.Writer, c.Request, blob.Name, info.ModTime(), f)
		return
	}
	c.Status(http.StatusNotFound)
}
