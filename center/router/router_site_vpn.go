package router

import (
	"net/http"
	"os"

	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
	"github.com/gin-gonic/gin"
	"github.com/toolkits/pkg/ginx"
)

func siteVPNLocal(c *gin.Context) {
	if _, managed := siteaccess.ManagedIdentity(c.Request.Context()); managed || c.MustGet("user").(*models.User).IsDisabled() {
		ginx.Bomb(http.StatusForbidden, "forbidden")
	}
	c.Next()
}

func siteVPNStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	socket := os.Getenv(sitevpn.SocketEnv)
	if socket == "" {
		ginx.NewRender(c).Data(sitevpn.Status{}, nil)
		return
	}
	status, err := sitevpn.Call(c.Request.Context(), socket, nil)
	if err != nil {
		status = sitevpn.Status{Enabled: true, State: "unavailable", Problem: "connector_unavailable"}
	}
	ginx.NewRender(c).Data(status, nil)
}

func siteVPNPair(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	socket := os.Getenv(sitevpn.SocketEnv)
	if socket == "" {
		ginx.NewRender(c).Message("connector_unavailable")
		return
	}
	var input sitevpn.PairRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	if err := c.ShouldBindJSON(&input); err != nil || len(input.Code) < 32 || len(input.Code) > 128 {
		ginx.NewRender(c).Message("invalid_code")
		return
	}
	status, err := sitevpn.Call(c.Request.Context(), socket, &input)
	ginx.NewRender(c).Data(status, err)
}
