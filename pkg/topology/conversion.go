package topology

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/internal/visiodraw"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/google/uuid"
	"github.com/toolkits/pkg/logger"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

func (s *Store) Start(ctx context.Context) func() {
	done := make(chan struct{})
	go func() {
		defer close(done)
		ticker := time.NewTicker(2 * time.Second)
		defer ticker.Stop()
		for ctx.Err() == nil {
			handled, err := s.processNext(ctx)
			if err != nil && ctx.Err() == nil {
				logger.Errorf("topology conversion queue: %v", err)
			}
			if handled && err == nil {
				continue
			}
			select {
			case <-ctx.Done():
				return
			case <-ticker.C:
			}
		}
	}()
	return func() { <-done }
}

func (s *Store) processNext(ctx context.Context) (bool, error) {
	now := time.Now()
	db := s.db.WithContext(ctx)
	available := db.Model(&models.TopologyVersion{}).
		Where("status = ? AND claim_until <= ? AND diagram_id IN (?)", Converting, now.UnixMilli(),
			db.Model(&models.TopologyDiagram{}).Select("id").Where("deleted = ?", false))
	var version models.TopologyVersion
	// Empty is a normal poll result. Keep First's primary-key ordering explicitly.
	result := available.Session(&gorm.Session{}).Order("id").Limit(1).Find(&version)
	if result.Error != nil || result.RowsAffected == 0 {
		return false, result.Error
	}
	token := uuid.NewString()
	result = available.Where("id = ?", version.ID).Updates(map[string]interface{}{
		"claim_token": token, "claim_until": now.Add(3 * time.Minute).UnixMilli(),
	})
	if result.Error != nil || result.RowsAffected == 0 {
		return false, result.Error
	}

	preview, err := s.convertFile(ctx, version)
	if ctx.Err() != nil {
		s.discard(preview)
		// This claim is already fenced if another node recovered it or a user supplied a preview.
		release, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		err = s.claim(s.db.WithContext(release), version.ID, token).Updates(map[string]interface{}{
			"claim_token": "", "claim_until": 0,
		}).Error
		return true, err
	}
	if err != nil {
		logger.Warningf("topology version %d conversion failed: %v", version.ID, err)
		return true, s.claim(db, version.ID, token).Updates(map[string]interface{}{
			"status": Failed, "claim_token": "", "claim_until": 0,
		}).Error
	}
	commitAttempted, err := s.publish(ctx, version, preview, "", token)
	if err != nil {
		if !commitAttempted {
			s.discard(preview)
		}
		if errors.Is(err, gorm.ErrRecordNotFound) || errors.Is(err, ErrConflict) {
			err = nil
		}
	}
	return true, err
}

func (s *Store) claim(db *gorm.DB, id int64, token string) *gorm.DB {
	return db.Model(&models.TopologyVersion{}).Where("id = ? AND status = ? AND claim_token = ? AND claim_until > ?", id, Converting, token, time.Now().UnixMilli())
}

func (s *Store) publish(ctx context.Context, version models.TopologyVersion, preview models.TopologyFile, by, token string) (bool, error) {
	return fileTransaction(s.db.WithContext(ctx), func(tx *gorm.DB) error {
		var diagram models.TopologyDiagram
		if err := active(tx, version.DiagramID).Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&diagram).Error; err != nil {
			return err
		}
		q := tx.Model(&models.TopologyVersion{}).Where("id = ? AND diagram_id = ? AND status <> ?", version.ID, version.DiagramID, Ready)
		if token != "" {
			q = s.claim(tx, version.ID, token)
		}
		if err := updateOne(q, map[string]interface{}{
			"preview_key": preview.Key, "preview_name": preview.Name, "preview_mime": preview.MIME, "preview_size": preview.Size,
			"preview_sha256": preview.SHA256, "preview_by": by, "status": Ready, "claim_token": "", "claim_until": 0,
		}); err != nil {
			return err
		}
		return active(tx, version.DiagramID).Where("current_sequence < ?", version.Sequence).Updates(map[string]interface{}{
			"current_sequence": version.Sequence, "current_version_id": version.ID,
		}).Error
	})
}

func (s *Store) convertFile(ctx context.Context, version models.TopologyVersion) (models.TopologyFile, error) {
	var empty models.TopologyFile
	source, err := s.filePath(version.Source)
	if err != nil {
		return empty, err
	}
	work, err := os.MkdirTemp(filepath.Join(s.files.Root, "temporary"), "visio-*")
	if err != nil {
		return empty, err
	}
	defer os.RemoveAll(work)
	input := filepath.Join(work, "drawing"+strings.ToLower(filepath.Ext(version.Source.Name)))
	// Link the immutable source on the same private filesystem to give Draw a safe name and extension.
	if err := os.Link(source, input); err != nil {
		return empty, err
	}
	outputDir := filepath.Join(work, "output")
	if err := os.Mkdir(outputDir, 0700); err != nil {
		return empty, err
	}
	if err := s.convert(ctx, input, outputDir); err != nil {
		return empty, err
	}
	output := filepath.Join(outputDir, "drawing.pdf")
	stat, err := os.Lstat(output)
	if err != nil || !stat.Mode().IsRegular() {
		return empty, errors.New("Draw did not produce a regular preview PDF")
	}
	file, err := os.Open(output)
	if err != nil {
		return empty, err
	}
	defer file.Close()
	return s.stage(Upload{Name: strings.TrimSuffix(version.Source.Name, filepath.Ext(version.Source.Name)) + ".pdf", Body: file}, true)
}

func (s *Store) convertVisio(parent context.Context, input, output string) error {
	switch os.Getenv("N9E_TOPOLOGY_SANDBOX") {
	case "":
		return visiodraw.Convert(parent, s.office, input, output)
	case "offline-vm":
		return visiodraw.Offline(parent, input, output)
	default:
		return errors.New("unknown topology sandbox")
	}
}
