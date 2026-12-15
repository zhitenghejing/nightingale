// Initialize a dedicated, empty offline database before publishing the UI.
package main

import (
	"fmt"
	"log"
	"regexp"
	"time"

	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/models/migrate"
	"github.com/ccfos/nightingale/v6/pkg/ormx"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/logger"
	"gorm.io/gorm/schema"
)

func main() {
	var pass, root string
	if _, err := fmt.Scan(&pass, &root); err != nil || !regexp.MustCompile("^[a-f0-9]{48}$").MatchString(pass) || !regexp.MustCompile("^[a-f0-9]{24}$").MatchString(root) {
		log.Fatal("invalid initial credentials")
	}
	db, err := gorm.Open(postgres.Open("host=db user=n9e dbname=n9e sslmode=disable password="+pass), &gorm.Config{Logger: logger.Default.LogMode(logger.Silent), NamingStrategy: schema.NamingStrategy{SingularTable: true}})
	if err != nil {
		log.Fatal("cannot connect to db")
	}
	var tables int64
	if err := db.Raw("SELECT count(*) FROM pg_tables WHERE schemaname='public'").Scan(&tables).Error; err != nil || tables != 0 {
		log.Fatal("requires an empty database")
	}
	if err := ormx.DataBaseInit(ormx.DBConfig{DBType: "postgres"}, db); err != nil {
		log.Fatal(err)
	}
	if err := migrate.MigrateTables(db); err != nil {
		log.Fatal(err)
	}
	deadline := time.Now().Add(time.Minute)
	for !db.Migrator().HasTable("alert_his_event") || !db.Migrator().HasTable("alert_cur_event") {
		if time.Now().After(deadline) {
			log.Fatal("migration timeout")
		}
		time.Sleep(time.Second)
	}
	ds := models.Datasource{}
	ds.Name, ds.Identifier = "Prometheus", "offline-prometheus"
	ds.PluginId, ds.PluginType, ds.PluginTypeName = 1, models.PROMETHEUS, "Prometheus Like"
	ds.Category, ds.ClusterName, ds.Status = "timeseries", "default", "enabled"
	ds.HTTPJson = models.HTTP{Url: "http://prometheus:9090", Timeout: 10000, DialTimeout: 3000, MaxIdleConnsPerHost: 10}
	ds.SettingsJson = map[string]interface{}{}
	ds.CreatedBy, ds.UpdatedBy = "system", "system"
	ds.CreatedAt, ds.UpdatedAt = time.Now().Unix(), time.Now().Unix()
	ds.IsDefault = true
	if err := ds.FE2DB(); err != nil {
		log.Fatal(err)
	}
	if err := db.Transaction(func(tx *gorm.DB) error {
		if r := tx.Table("users").Where("username = ?", "root").Update("password", root); r.Error != nil || r.RowsAffected != 1 {
			return fmt.Errorf("root setup failed")
		}
		return tx.Create(&ds).Error
	}); err != nil {
		log.Fatal(err)
	}
}
