package router

import (
	"context"
	"github.com/ccfos/nightingale/v6/memsto"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/aop"
	nctx "github.com/ccfos/nightingale/v6/pkg/ctx"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/sqlite"
	"gorm.io/gorm"
	"testing"
)

func TestMessageTemplateWritePermissions(t *testing.T) {
	db, err := gorm.Open(sqlite.Open(":memory:"), &gorm.Config{})
	require.NoError(t, err)
	pool, _ := db.DB()
	pool.SetMaxOpenConns(1)
	t.Cleanup(func() { pool.Close() })
	require.NoError(t, db.AutoMigrate(&models.User{}, &models.UserGroupMember{}, &models.RoleOperation{}, &models.MessageTemplate{}, &models.NotifyRule{}))
	for _, u := range []models.User{{Id: 1, Username: "collection-admin", Roles: "Admin"}, {Id: 2, Username: "collection-reader", Roles: "Reader"}, {Id: 3, Username: "collection-outsider", Roles: "Writer"}} {
		require.NoError(t, db.Create(&u).Error)
	}
	rt := &Router{Ctx: nctx.NewContext(context.Background(), db, true), UserCache: &memsto.UserCacheType{}}
	rt.HTTP.ProxyAuth.Enable = true
	rt.HTTP.ProxyAuth.HeaderUserNameKey = "X-Collection-Test-User"
	require.NoError(t, models.RoleOperationBind(rt.Ctx, "Reader", []string{"/notification-templates"}))
	require.NoError(t, models.RoleOperationBind(rt.Ctx, "Writer", []string{"/notification-templates", "/notification-templates/add", "/notification-templates/put", "/notification-templates/del"}))
	r := gin.New()
	r.Use(aop.Recovery())
	r.POST("/message-templates", rt.auth(), rt.user(), rt.perm("/notification-templates/add"), rt.messageTemplatesAdd)
	r.PUT("/message-template/:id", rt.auth(), rt.user(), rt.perm("/notification-templates/put"), rt.messageTemplatePut)
	r.DELETE("/message-templates", rt.auth(), rt.user(), rt.perm("/notification-templates/del"), rt.messageTemplatesDel)
	r.GET("/message-template/:id", rt.auth(), rt.user(), rt.perm("/notification-templates"), rt.messageTemplateGet)
	r.POST("/events-message", rt.auth(), rt.user(), rt.eventsMessage)
	tpl := models.MessageTemplate{ID: 1, Name: "Shared", Ident: "shared", Private: 0, UserGroupIds: []int64{10}, Content: map[string]string{"text": "original"}}
	require.NoError(t, db.Create(&tpl).Error)
	for _, user := range []string{"collection-reader", "collection-outsider"} {
		require.Equal(t, 200, collectionCall(r, "GET", "/message-template/1", nil, user).Code)
		require.Equal(t, 403, collectionCall(r, "POST", "/message-templates", []models.MessageTemplate{tpl}, user).Code)
		require.Equal(t, 403, collectionCall(r, "PUT", "/message-template/1", tpl, user).Code)
		require.Equal(t, 403, collectionCall(r, "DELETE", "/message-templates", map[string]interface{}{"ids": []int64{1}}, user).Code)
		preview := collectionCall(r, "POST", "/events-message", map[string]interface{}{"use_mock_event": true, "tpl": map[string]interface{}{"content": map[string]string{"text": "preview"}}}, user)
		require.Equal(t, 200, preview.Code, preview.Body.String())
		require.Contains(t, preview.Body.String(), "preview")
	}
	// Membership alone does not grant the read-only role any write operation.
	require.NoError(t, db.Create(&models.UserGroupMember{UserId: 2, GroupId: 10}).Error)
	require.Equal(t, 403, collectionCall(r, "PUT", "/message-template/1", tpl, "collection-reader").Code)
	require.NoError(t, db.Create(&models.UserGroupMember{UserId: 3, GroupId: 10}).Error)
	tpl.Content["text"] = "saved"
	require.Equal(t, 200, collectionCall(r, "PUT", "/message-template/1", tpl, "collection-outsider").Code)
	var saved models.MessageTemplate
	require.NoError(t, db.First(&saved, 1).Error)
	require.Equal(t, "saved", saved.Content["text"])
	tpl.ID = 0
	tpl.Name = "New"
	require.Equal(t, 200, collectionCall(r, "POST", "/message-templates", []models.MessageTemplate{tpl}, "collection-outsider").Code)
	require.Equal(t, 200, collectionCall(r, "DELETE", "/message-templates", map[string]interface{}{"ids": []int64{1}}, "collection-outsider").Code)
	tpl.ID = 3
	tpl.Ident = "unowned"
	tpl.UserGroupIds = nil
	require.NoError(t, db.Create(&tpl).Error)
	require.Equal(t, 200, collectionCall(r, "PUT", "/message-template/3", tpl, "collection-admin").Code)
}
