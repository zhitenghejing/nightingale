package router

import (
	"net/http"

	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/sitevpn"
	"github.com/gin-gonic/gin"
	"github.com/toolkits/pkg/ginx"
)

func siteVPNLocal(c *gin.Context) {
	if _, managed := siteaccess.ManagedIdentity(c.Request.Context()); managed || c.GetBool(managedLANSessionKey) || c.MustGet("user").(*models.User).IsDisabled() {
		ginx.Bomb(http.StatusForbidden, "forbidden")
	}
	c.Next()
}

func (rt *Router) siteVPNSocket() string {
	return sitevpn.Socket(rt.Center.SiteVPNSocket)
}

func (rt *Router) siteVPNRuntimeStatus(status sitevpn.Status) sitevpn.Status {
	if s := status.Access; s != nil && s.State == "pending" {
		switch {
		case !rt.Center.SiteAccess.Enable:
			s.State = "disabled"
		case rt.SiteAccess != nil || rt.Center.SiteAccess.SiteID != "":
			s.State = "static"
		case rt.PairedSite != nil:
			s.State = rt.PairedSite.State(s.SiteID)
		}
	}
	return status
}

func (rt *Router) siteVPNStatus(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	socket := rt.siteVPNSocket()
	if socket == "" {
		ginx.NewRender(c).Data(sitevpn.Status{}, nil)
		return
	}
	status, err := sitevpn.Call(c.Request.Context(), socket, nil)
	if err != nil {
		status = sitevpn.Status{State: "unavailable", Problem: err.Error()}
	}
	status.Configured = true
	ginx.NewRender(c).Data(rt.siteVPNRuntimeStatus(status), nil)
}

func (rt *Router) siteVPNPair(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	socket := rt.siteVPNSocket()
	if socket == "" {
		ginx.NewRender(c).Message("connector_unavailable")
		return
	}
	var input sitevpn.PairRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, sitevpn.MaxPairBody)
	if err := c.ShouldBindJSON(&input); err != nil {
		ginx.NewRender(c).Message("invalid_code")
		return
	}
	origin, ok := sitevpn.EnrollmentOrigin(input.Code)
	if !ok {
		ginx.NewRender(c).Message("invalid_code")
		return
	}
	if origin != "" && input.GVAOrigin != "" && origin != sitevpn.NormalizeOrigin(input.GVAOrigin) {
		ginx.NewRender(c).Message("origin_locked")
		return
	}
	status, err := sitevpn.Call(c.Request.Context(), socket, &input)
	ginx.NewRender(c).Data(rt.siteVPNRuntimeStatus(status), err)
}

func (rt *Router) siteVPNTest(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	socket := rt.siteVPNSocket()
	if socket == "" {
		ginx.NewRender(c).Message("connector_unavailable")
		return
	}
	status, err := sitevpn.Test(c.Request.Context(), socket)
	ginx.NewRender(c).Data(rt.siteVPNRuntimeStatus(status), err)
}

func (rt *Router) siteVPNDelete(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	socket := rt.siteVPNSocket()
	if socket == "" {
		ginx.NewRender(c).Message("connector_unavailable")
		return
	}
	status, err := sitevpn.Delete(c.Request.Context(), socket)
	ginx.NewRender(c).Data(rt.siteVPNRuntimeStatus(status), err)
}

func (rt *Router) siteVPNEnable(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	socket := rt.siteVPNSocket()
	if socket == "" {
		ginx.NewRender(c).Message("connector_unavailable")
		return
	}
	var input sitevpn.EnableRequest
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 128)
	if c.ShouldBindJSON(&input) != nil || input.Enabled == nil {
		ginx.NewRender(c).Message("invalid_request")
		return
	}
	status, err := sitevpn.SetEnabled(c.Request.Context(), socket, *input.Enabled)
	ginx.NewRender(c).Data(rt.siteVPNRuntimeStatus(status), err)
}

func (rt *Router) siteVPNLANCA(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	socket := rt.Center.AutomaticSiteSocket()
	if socket == "" || rt.SiteAccess != nil {
		c.Status(http.StatusNotFound)
		return
	}
	value, err := sitevpn.ReadInstallation(c.Request.Context(), socket)
	if err != nil || value == nil {
		c.Status(http.StatusServiceUnavailable)
		return
	}
	raw, fingerprint, _ := value.Access.PublicCA()
	if fingerprint == "" || c.Query("fingerprint") != fingerprint {
		c.Status(http.StatusConflict)
		return
	}
	c.Header("Content-Disposition", `attachment; filename="nightingale-site-ca.crt"`)
	c.Header("X-Content-Type-Options", "nosniff")
	c.Data(http.StatusOK, "application/x-pem-file", raw)
}
