package collection

import (
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/google/uuid"
	"github.com/pelletier/go-toml/v2"
	"gorm.io/gorm"
)

type SSHHostKeyProbeInput struct {
	Address           string `json:"address"`
	Port              int    `json:"port"`
	GroupID           int64  `json:"group_id"`
	CollectorID       string `json:"collector_id"`
	TemplateVersionID string `json:"template_version_id"`
}

func (s *Store) CreateSSHHostKeyProbe(scope Scope, f SSHHostKeyProbeInput) (models.MonitorProbe, error) {
	var out models.MonitorProbe
	if err := scope.Check(f.GroupID, true); err != nil {
		return out, err
	}
	address, err := netip.ParseAddr(f.Address)
	if err != nil || address.Zone() != "" || f.Port < 1 || f.Port > 65535 {
		return out, bad("invalid SSH host-key endpoint")
	}
	err = s.write(func(tx *gorm.DB) error {
		if err := lockProbeScope(tx, scope, f.GroupID); err != nil {
			return err
		}
		if err := groupExists(tx, f.GroupID); err != nil {
			return err
		}
		c, err := s.collector(tx, f.CollectorID)
		if err != nil {
			return err
		}
		if !c.Enabled {
			return conflict("collector is disabled")
		}
		doc, err := loadTemplate(tx, f.TemplateVersionID)
		if err != nil {
			return err
		}
		if doc.Catalog == nil || doc.Catalog.Definition.Adapter != "ssh" {
			return bad("host key discovery requires a published SSH template")
		}
		if err := checkProbeQuota(tx, scope, f.GroupID, f.CollectorID); err != nil {
			return err
		}
		now := time.Now()
		out = models.MonitorProbe{ID: uuid.NewString(), GroupID: f.GroupID, CollectorID: c.ID, CreatedBy: scope.ActorID,
			Revision: uuid.NewString(), CreatedAt: now.Unix(), Deadline: now.Add(90 * time.Second).Unix(), State: "waiting", Kind: sshHostKeyProbe}
		instance := sshInstance{
			Address: net.JoinHostPort(address.String(), strconv.Itoa(f.Port)), TimeoutSeconds: 8,
			Probe: true, DiscoverHostKey: true,
			Labels: map[string]string{"ident": address.String(), "collection_mode": "probe", "probe_id": out.ID,
				"collection_collector_id": c.ID, "collection_revision": out.Revision},
		}
		body, err := toml.Marshal(sshConfig{Interval: 15, Instances: []sshInstance{instance}})
		if err != nil {
			return err
		}
		return s.publishProbe(tx, scope, &c, &out, sshPlugin, ConfigContent{Format: "toml", Config: string(body)})
	})
	return out, err
}
