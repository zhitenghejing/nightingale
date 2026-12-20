package router

import (
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/ccfos/nightingale/v6/center/siteaccess"
	"github.com/ccfos/nightingale/v6/models"
	"github.com/ccfos/nightingale/v6/pkg/cas"
	"github.com/ccfos/nightingale/v6/pkg/dingtalk"
	"github.com/ccfos/nightingale/v6/pkg/feishu"
	"github.com/ccfos/nightingale/v6/pkg/ginx"
	"github.com/ccfos/nightingale/v6/pkg/ldapx"
	"github.com/ccfos/nightingale/v6/pkg/logx"
	"github.com/ccfos/nightingale/v6/pkg/oauth2x"
	"github.com/ccfos/nightingale/v6/pkg/secu"

	"github.com/dgrijalva/jwt-go"
	"github.com/gin-gonic/gin"
	"github.com/pelletier/go-toml/v2"
	"github.com/pkg/errors"
	"gorm.io/gorm"
)

type loginForm struct {
	Username    string `json:"username" binding:"required"`
	Password    string `json:"password" binding:"required"`
	Captchaid   string `json:"captchaid"`
	Verifyvalue string `json:"verifyvalue"`
}

func (rt *Router) loginPost(c *gin.Context) {
	var f loginForm
	ginx.BindJSON(c, &f)

	rctx := c.Request.Context()
	logx.Infof(rctx, "username:%s login from:%s", f.Username, c.ClientIP())

	if rt.HTTP.ShowCaptcha.Enable {
		if !CaptchaVerify(f.Captchaid, f.Verifyvalue) {
			ginx.NewRender(c).Message("incorrect verification code")
			return
		}
	}
	authPassWord := f.Password
	// need decode
	if rt.HTTP.RSA.OpenRSA {
		decPassWord, err := secu.Decrypt(f.Password, rt.HTTP.RSA.RSAPrivateKey, rt.HTTP.RSA.RSAPassWord)
		if err != nil {
			logx.Errorf(rctx, "RSA Decrypt failed: %v username: %s", err, f.Username)
			ginx.NewRender(c).Message(err)
			return
		}
		authPassWord = decPassWord
	}

	reqCtx := rt.Ctx.WithContext(rctx)

	var user *models.User
	var err error
	lc := rt.Sso.LDAP.Copy()
	if lc.Enable {
		user, err = ldapx.LdapLogin(reqCtx, f.Username, authPassWord, lc.DefaultRoles, lc.DefaultTeams, lc)
		if err != nil {
			logx.Debugf(rctx, "ldap login failed: %v username: %s", err, f.Username)
			var errLoginInN9e error
			// to use n9e as the minimum guarantee for login
			if user, errLoginInN9e = models.PassLogin(reqCtx, rt.Redis, f.Username, authPassWord); errLoginInN9e != nil {
				ginx.NewRender(c).Message("ldap login failed: %v; n9e login failed: %v", err, errLoginInN9e)
				return
			}
		} else {
			user.RolesLst = strings.Fields(user.Roles)
		}
	} else {
		user, err = models.PassLogin(reqCtx, rt.Redis, f.Username, authPassWord)
		ginx.Dangerous(err)
	}

	if user == nil {
		// Theoretically impossible
		ginx.NewRender(c).Message("Username or password invalid")
		return
	}

	if user.IsDisabled() {
		ginx.NewRender(c).Message(models.ErrUserDisabled)
		return
	}

	if !rt.unmanagedSiteUser(c, user.Id) {
		ginx.NewRender(c).Message("site identity login required")
		return
	}

	userIdentity := fmt.Sprintf("%d-%s", user.Id, user.Username)

	ts, err := rt.createTokens(rt.HTTP.JWTAuth.SigningKey, userIdentity, user.SessionEpoch)
	ginx.Dangerous(err)
	ginx.Dangerous(rt.createAuth(c.Request.Context(), userIdentity, ts))

	ginx.NewRender(c).Data(gin.H{
		"user":          user,
		"access_token":  ts.AccessToken,
		"refresh_token": ts.RefreshToken,
	}, nil)
}

func (rt *Router) logoutPost(c *gin.Context) {
	rctx := c.Request.Context()
	logx.Infof(rctx, "username:%s logout from:%s", c.GetString("username"), c.ClientIP())
	metadata, err := rt.extractTokenMetadata(c.Request)
	if err != nil {
		ginx.NewRender(c, http.StatusBadRequest).Message("failed to parse jwt token")
		return
	}

	delErr := rt.deleteTokens(c.Request.Context(), metadata)
	if delErr != nil {
		ginx.NewRender(c).Message(http.StatusText(http.StatusInternalServerError))
		return
	}

	var logoutAddr string
	user := c.MustGet("user").(*models.User)

	// 获取用户的 id_token
	idToken, err := rt.fetchIdToken(c.Request.Context(), user.Id)
	if err != nil {
		logx.Debugf(rctx, "fetch id_token failed: %v, user_id: %d", err, user.Id)
		idToken = "" // 如果获取失败，使用空字符串
	}

	// 删除 id_token
	rt.deleteIdToken(c.Request.Context(), user.Id)

	switch user.Belong {
	case "oidc", models.ManagedOIDCSource:
		if oidc := rt.Sso.CurrentOIDC(); oidc != nil {
			logoutAddr = oidc.GetSsoLogoutAddr(idToken)
		}
	case "cas":
		logoutAddr = rt.Sso.CAS.GetSsoLogoutAddr()
	case "oauth2":
		logoutAddr = rt.Sso.OAuth2.GetSsoLogoutAddr()
	}

	ginx.NewRender(c).Data(logoutAddr, nil)
}

type refreshForm struct {
	RefreshToken string `json:"refresh_token" binding:"required"`
}

func (rt *Router) refreshPost(c *gin.Context) {
	var f refreshForm
	ginx.BindJSON(c, &f)

	// verify the token
	token, err := jwt.Parse(f.RefreshToken, func(token *jwt.Token) (interface{}, error) {
		if _, ok := token.Method.(*jwt.SigningMethodHMAC); !ok {
			return nil, fmt.Errorf("unexpected jwt signing method: %v", token.Header["alg"])
		}
		return []byte(rt.HTTP.JWTAuth.SigningKey), nil
	})

	// if there is an error, the token must have expired
	if err != nil {
		// redirect to login page
		ginx.NewRender(c, http.StatusUnauthorized).Message("refresh token expired")
		return
	}

	// Since token is valid, get the uuid:
	claims, ok := token.Claims.(jwt.MapClaims) //the token claims should conform to MapClaims
	if ok && token.Valid {
		refreshUuid, ok := claims["refresh_uuid"].(string) //convert the interface to string
		if !ok {
			// Theoretically impossible
			ginx.NewRender(c, http.StatusUnauthorized).Message("failed to parse refresh_uuid from jwt")
			return
		}

		// 看这个 token 是否还存在 redis 中
		val, err := rt.fetchAuth(c.Request.Context(), refreshUuid)
		if err != nil || val == "" {
			ginx.NewRender(c, http.StatusUnauthorized).Message("refresh token expired")
			return
		}

		userIdentity, ok := claims["user_identity"].(string)
		if !ok {
			// Theoretically impossible
			ginx.NewRender(c, http.StatusUnauthorized).Message("failed to parse user_identity from jwt")
			return
		}

		userid, err := strconv.ParseInt(strings.Split(userIdentity, "-")[0], 10, 64)
		if err != nil {
			ginx.NewRender(c, http.StatusUnauthorized).Message("failed to parse user_identity from jwt")
			return
		}

		u, err := models.UserGetById(rt.Ctx, userid)
		if err != nil {
			ginx.NewRender(c, http.StatusInternalServerError).Message("failed to query user by id")
			return
		}

		if u == nil {
			// user already deleted
			ginx.NewRender(c, http.StatusUnauthorized).Message("user already deleted")
			return
		}

		// 账号已被禁用：顺手把这条会话从 redis 里清掉，并让刷新失败。
		// 不然前端拿到接口 401 会来刷 token、刷成功又整页重载、再 401，
		// 页面就一直白屏转圈，等不到登录页
		if u.IsDisabled() {
			rt.deleteAuth(c.Request.Context(), refreshUuid)
			rt.deleteAuth(c.Request.Context(), strings.Split(refreshUuid, "++")[0])
			ginx.NewRender(c, http.StatusUnauthorized).Message(models.ErrUserDisabled)
			return
		}

		if sessionEpoch(claims) != strconv.FormatInt(u.SessionEpoch, 10) {
			rt.deleteAuth(c.Request.Context(), refreshUuid)
			rt.deleteAuth(c.Request.Context(), strings.Split(refreshUuid, "++")[0])
			ginx.NewRender(c, http.StatusUnauthorized).Message("session expired")
			return
		}

		managedLAN, _ := claims[managedLANClaim].(bool)
		version, err := lanSessionVersion(claims)
		if err != nil || managedLAN && !rt.validLANClient(claims) {
			ginx.NewRender(c, http.StatusUnauthorized).Message("invalid site session version")
			return
		}
		if allowed, _ := rt.siteLANAccess(c, u.Id, managedLAN, version, false); !allowed {
			ginx.NewRender(c, http.StatusUnauthorized).Message("site access is no longer available")
			return
		}

		// Delete the previous Refresh Token
		err = rt.deleteAuth(c.Request.Context(), refreshUuid)
		if err != nil {
			ginx.NewRender(c, http.StatusUnauthorized).Message(http.StatusText(http.StatusInternalServerError))
			return
		}

		// Delete previous Access Token
		rt.deleteAuth(c.Request.Context(), strings.Split(refreshUuid, "++")[0])

		// Create new pairs of refresh and access tokens
		binding, _ := claims[lanClientClaim].(string)
		ts, err := rt.createSessionTokens(rt.HTTP.JWTAuth.SigningKey, userIdentity, u.SessionEpoch, managedLAN, version, binding)
		ginx.Dangerous(err)
		ginx.Dangerous(rt.createAuth(c.Request.Context(), userIdentity, ts))

		// 延长 id_token 的过期时间，使其与新的 refresh token 生命周期保持一致
		// 注意：这里不会获取新的 id_token，只是延长 Redis 中现有 id_token 的 TTL
		if idToken, err := rt.fetchIdToken(c.Request.Context(), userid); err == nil && idToken != "" {
			if err := rt.saveIdToken(c.Request.Context(), userid, idToken); err != nil {
				logx.Debugf(c.Request.Context(), "refresh id_token ttl failed: %v, user_id: %d", err, userid)
			}
		}

		ginx.NewRender(c).Data(gin.H{
			"access_token":  ts.AccessToken,
			"refresh_token": ts.RefreshToken,
		}, nil)
	} else {
		// redirect to login page
		ginx.NewRender(c, http.StatusUnauthorized).Message("refresh token expired")
	}
}

func (rt *Router) loginRedirect(c *gin.Context) {
	redirect := localLoginRedirect(c.Query("redirect"))

	v, exists := c.Get("userid")
	if exists {
		userid := v.(int64)
		user, err := models.UserGetById(rt.Ctx, userid)
		ginx.Dangerous(err)
		if user == nil {
			ginx.Bomb(200, "user not found")
		}

		if user.Username != "" { // already login
			ginx.NewRender(c).Data(redirect, nil)
			return
		}
	}

	if !rt.browserOIDCEnabled() {
		ginx.NewRender(c).Data("", nil)
		return
	}

	var destination string
	var err error
	if login, managed := rt.managedOIDCLogin(); managed {
		loginEntryHeaders(c)
		destination, err = rt.managedAuthorizationURL(c, login, redirect, false)
	} else {
		destination, err = rt.browserAuthorizationURL(c, redirect, false)
	}
	ginx.Dangerous(err)
	ginx.NewRender(c).Data(destination, err)
}

func localLoginRedirect(redirect string) string {
	if parsed, err := url.ParseRequestURI(redirect); err != nil || parsed.IsAbs() ||
		!strings.HasPrefix(redirect, "/") || strings.HasPrefix(redirect, "//") || strings.Contains(redirect, "\\") {
		return "/"
	}
	return redirect
}

func (rt *Router) browserAuthorizationURL(c *gin.Context, redirect string, interactive bool) (string, error) {
	browser, _ := c.Cookie("n9e_oidc_browser")
	if len(browser) != 43 {
		var raw [32]byte
		_, _ = rand.Read(raw[:])
		browser = base64.RawURLEncoding.EncodeToString(raw[:])
	}
	var destination string
	var err error
	pair := rt.currentPair()
	oidc := rt.Sso.CurrentOIDC()
	if oidc == nil {
		return "", errors.New("OIDC unavailable")
	}
	if interactive && pair == nil {
		destination, err = oidc.AuthorizeInteractiveBrowser(c.Request.Context(), rt.Redis, redirect, browser)
	} else {
		destination, err = oidc.AuthorizeBrowser(c.Request.Context(), rt.Redis, redirect, lanBrowserBinding(pair, oidc, browser))
	}
	if err != nil {
		return "", err
	}
	c.SetSameSite(http.SameSiteLaxMode)
	c.SetCookie("n9e_oidc_browser", browser, 600, "/", "", strings.HasPrefix(oidc.CallbackAddr, "https://"), true)
	return destination, nil
}

type CallbackOutput struct {
	Redirect     string       `json:"redirect"`
	User         *models.User `json:"user"`
	AccessToken  string       `json:"access_token"`
	RefreshToken string       `json:"refresh_token"`
}

func (rt *Router) loginCallback(c *gin.Context) {
	if !rt.browserOIDCEnabled() {
		ginx.NewRender(c).Data(CallbackOutput{}, errors.New("OIDC login unavailable"))
		return
	}
	rctx := c.Request.Context()
	code := ginx.QueryStr(c, "code", "")
	state := ginx.QueryStr(c, "state", "")

	browser, _ := c.Cookie("n9e_oidc_browser")
	if len(browser) != 43 {
		ginx.NewRender(c).Data(CallbackOutput{}, errors.New("invalid OIDC browser state"))
		return
	}
	pair := rt.currentPair()
	oidc := rt.Sso.CurrentOIDC()
	if oidc == nil {
		ginx.NewRender(c).Data(CallbackOutput{}, errors.New("OIDC unavailable"))
		return
	}
	ret, err := oidc.CallbackBrowser(rctx, rt.Redis, code, state, lanBrowserBinding(pair, oidc, browser))
	if err != nil {
		logx.Warningf(rctx, "OIDC callback rejected: %v", err)
		ginx.NewRender(c).Data(CallbackOutput{}, err)
		return
	}

	var user *models.User
	var sessionVersion uint64
	if pair != rt.currentPair() || oidc != rt.Sso.CurrentOIDC() || (pair != nil && pair.Service.ClientBinding(oidc) == "") {
		ginx.NewRender(c).Data(CallbackOutput{}, errors.New("site changed during login"))
		return
	}
	managed := rt.Center.SiteAccess.Enable || pair != nil
	if managed {
		access := rt.SiteAccess
		if pair != nil {
			access = pair.Service
		}
		if access == nil {
			ginx.NewRender(c).Data(CallbackOutput{}, errors.New("site identity service unavailable"))
			return
		}
		user, sessionVersion, err = access.LoginEmployee(rctx, ret.Issuer, ret.Subject, ret.Username)
		if err != nil {
			ginx.NewRender(c).Data(CallbackOutput{}, errors.New("site access not approved"))
			return
		}
	} else {
		if rt.PairedSite != nil && !siteaccess.UnmanagedSubject(rctx, rt.Ctx.DB, ret.Issuer, ret.Subject) {
			ginx.NewRender(c).Data(CallbackOutput{}, errors.New("site access not approved"))
			return
		}
		user, err = models.UserGet(rt.Ctx, "username=?", ret.Username)
		ginx.Dangerous(err)

		if user != nil {
			if !rt.unmanagedSiteUser(c, user.Id) {
				ginx.NewRender(c).Data(CallbackOutput{}, errors.New("site access not approved"))
				return
			}
			if oidc.CoverAttributes {
				updatedFields := user.UpdateSsoFields("oidc", ret.Nickname, ret.Phone, ret.Email)
				ginx.Dangerous(user.Update(rt.Ctx, "update_at", updatedFields...))
			}
		} else {
			user = new(models.User)
			user.FullSsoFields("oidc", ret.Username, ret.Nickname, ret.Phone, ret.Email, oidc.DefaultRoles)
			// create user from oidc
			ginx.Dangerous(user.Add(rt.Ctx))

			joinedTeams := make([]int64, 0, len(oidc.DefaultTeams))
			for _, gid := range oidc.DefaultTeams {
				if err := models.UserGroupMemberAdd(rt.Ctx, gid, user.Id); err != nil {
					logx.Errorf(rctx, "user:%v UserGroupMemberAdd: %s", user, err)
					continue
				}
				joinedTeams = append(joinedTeams, gid)
			}

			if err := models.UserGroupTouch(rt.Ctx, joinedTeams...); err != nil {
				logx.Errorf(rctx, "user:%v UserGroupTouch: %s", user, err)
			}
		}
	}

	// 与本文件其余失败分支一致：回调统一返回 CallbackOutput + 错误，前端据此提示
	if user.IsDisabled() {
		ginx.NewRender(c).Data(CallbackOutput{}, errors.New(models.ErrUserDisabled))
		return
	}

	// set user login state
	userIdentity := fmt.Sprintf("%d-%s", user.Id, user.Username)
	binding := ""
	if pair != nil {
		binding = pair.Service.ClientBinding(oidc)
	}
	ts, err := rt.createSessionTokens(rt.HTTP.JWTAuth.SigningKey, userIdentity, user.SessionEpoch, managed, sessionVersion, binding)
	ginx.Dangerous(err)
	ginx.Dangerous(rt.createAuth(rctx, userIdentity, ts))

	// 保存 id_token 到 Redis，用于登出时使用
	if ret.IdToken != "" {
		if err := rt.saveIdToken(rctx, user.Id, ret.IdToken); err != nil {
			logx.Errorf(rctx, "save id_token failed: %v, user_id: %d", err, user.Id)
		}
	}

	rt.clearLANAdminReturn(c)
	redirect := localLoginRedirect(ret.Redirect)
	if target, err := url.ParseRequestURI(redirect); err == nil && strings.TrimSuffix(target.Path, "/") == "/login" {
		redirect = "/"
	}

	ginx.NewRender(c).Data(CallbackOutput{
		Redirect:     redirect,
		User:         user,
		AccessToken:  ts.AccessToken,
		RefreshToken: ts.RefreshToken,
	}, nil)
}

type RedirectOutput struct {
	Redirect string `json:"redirect"`
	State    string `json:"state"`
}

func (rt *Router) loginRedirectCas(c *gin.Context) {
	redirect := ginx.QueryStr(c, "redirect", "/")

	v, exists := c.Get("userid")
	if exists {
		userid := v.(int64)
		user, err := models.UserGetById(rt.Ctx, userid)
		ginx.Dangerous(err)
		if user == nil {
			ginx.Bomb(200, "user not found")
		}

		if user.Username != "" { // already login
			ginx.NewRender(c).Data(redirect, nil)
			return
		}
	}

	if !rt.Sso.CAS.Enable {
		logx.Errorf(c.Request.Context(), "cas is not enable")
		ginx.NewRender(c).Data("", nil)
		return
	}

	redirect, state, err := rt.Sso.CAS.Authorize(rt.Redis, redirect)

	ginx.Dangerous(err)
	ginx.NewRender(c).Data(RedirectOutput{
		Redirect: redirect,
		State:    state,
	}, err)
}

func (rt *Router) loginCallbackCas(c *gin.Context) {
	rctx := c.Request.Context()
	ticket := ginx.QueryStr(c, "ticket", "")
	state := ginx.QueryStr(c, "state", "")
	ret, err := rt.Sso.CAS.ValidateServiceTicket(rctx, ticket, state, rt.Redis)
	if err != nil {
		logx.Errorf(rctx, "ValidateServiceTicket: %s", err)
		ginx.NewRender(c).Data("", err)
		return
	}
	user, err := models.UserGet(rt.Ctx, "username=?", ret.Username)
	if err != nil {
		logx.Errorf(rctx, "UserGet: %s", err)
	}
	ginx.Dangerous(err)
	if user != nil {
		if rt.Sso.CAS.CoverAttributes {
			updatedFields := user.UpdateSsoFields("cas", ret.Nickname, ret.Phone, ret.Email)
			ginx.Dangerous(user.Update(rt.Ctx, "update_at", updatedFields...))
		}
	} else {
		user = new(models.User)
		user.FullSsoFields("cas", ret.Username, ret.Nickname, ret.Phone, ret.Email, rt.Sso.CAS.DefaultRoles)
		// create user from cas
		ginx.Dangerous(user.Add(rt.Ctx))
	}

	// 与本文件其余失败分支一致：回调统一返回 CallbackOutput + 错误，前端据此提示
	if user.IsDisabled() {
		ginx.NewRender(c).Data(CallbackOutput{}, errors.New(models.ErrUserDisabled))
		return
	}

	// set user login state
	userIdentity := fmt.Sprintf("%d-%s", user.Id, user.Username)
	ts, err := rt.createTokens(rt.HTTP.JWTAuth.SigningKey, userIdentity, user.SessionEpoch)
	if err != nil {
		logx.Errorf(rctx, "createTokens: %s", err)
	}
	ginx.Dangerous(err)
	ginx.Dangerous(rt.createAuth(rctx, userIdentity, ts))

	redirect := "/"
	if ret.Redirect != "/login" {
		redirect = ret.Redirect
	}
	ginx.NewRender(c).Data(CallbackOutput{
		Redirect:     redirect,
		User:         user,
		AccessToken:  ts.AccessToken,
		RefreshToken: ts.RefreshToken,
	}, nil)
}

func (rt *Router) loginRedirectOAuth(c *gin.Context) {
	redirect := ginx.QueryStr(c, "redirect", "/")

	v, exists := c.Get("userid")
	if exists {
		userid := v.(int64)
		user, err := models.UserGetById(rt.Ctx, userid)
		ginx.Dangerous(err)
		if user == nil {
			ginx.Bomb(200, "user not found")
		}

		if user.Username != "" { // already login
			ginx.NewRender(c).Data(redirect, nil)
			return
		}
	}

	if !rt.Sso.OAuth2.Enable {
		ginx.NewRender(c).Data("", nil)
		return
	}

	redirect, err := rt.Sso.OAuth2.Authorize(rt.Redis, redirect)
	ginx.Dangerous(err)

	ginx.NewRender(c).Data(redirect, err)
}

func (rt *Router) loginRedirectDingTalk(c *gin.Context) {
	redirect := ginx.QueryStr(c, "redirect", "/")

	v, exists := c.Get("userid")
	if exists {
		userid := v.(int64)
		user, err := models.UserGetById(rt.Ctx, userid)
		ginx.Dangerous(err)
		if user == nil {
			ginx.Bomb(200, "user not found")
		}

		if user.Username != "" { // already login
			ginx.NewRender(c).Data(redirect, nil)
			return
		}
	}

	if !rt.Sso.DingTalk.Enable {
		ginx.NewRender(c).Data("", nil)
		return
	}

	redirect, err := rt.Sso.DingTalk.Authorize(rt.Redis, redirect)
	ginx.Dangerous(err)

	ginx.NewRender(c).Data(redirect, err)
}

func (rt *Router) loginCallbackDingTalk(c *gin.Context) {
	rctx := c.Request.Context()
	code := ginx.QueryStr(c, "code", "")
	state := ginx.QueryStr(c, "state", "")

	ret, err := rt.Sso.DingTalk.Callback(rt.Redis, rctx, code, state)
	if err != nil {
		logx.Errorf(rctx, "sso_callback DingTalk fail. code:%s, state:%s, get ret: %+v. error: %v", code, state, ret, err)
		ginx.NewRender(c).Data(CallbackOutput{}, err)
		return
	}

	user, err := models.UserGet(rt.Ctx, "username=?", ret.Username)
	ginx.Dangerous(err)

	if user != nil {
		if rt.Sso.DingTalk.DingTalkConfig.CoverAttributes {
			updatedFields := user.UpdateSsoFields(dingtalk.SsoTypeName, ret.Nickname, ret.Phone, ret.Email)
			ginx.Dangerous(user.Update(rt.Ctx, "update_at", updatedFields...))
		}
	} else {
		user = new(models.User)
		user.FullSsoFields(dingtalk.SsoTypeName, ret.Username, ret.Nickname, ret.Phone, ret.Email, rt.Sso.DingTalk.DingTalkConfig.DefaultRoles)
		// create user from dingtalk
		ginx.Dangerous(user.Add(rt.Ctx))
	}

	// 与本文件其余失败分支一致：回调统一返回 CallbackOutput + 错误，前端据此提示
	if user.IsDisabled() {
		ginx.NewRender(c).Data(CallbackOutput{}, errors.New(models.ErrUserDisabled))
		return
	}

	// set user login state
	userIdentity := fmt.Sprintf("%d-%s", user.Id, user.Username)
	ts, err := rt.createTokens(rt.HTTP.JWTAuth.SigningKey, userIdentity, user.SessionEpoch)
	ginx.Dangerous(err)
	ginx.Dangerous(rt.createAuth(c.Request.Context(), userIdentity, ts))

	redirect := "/"
	if ret.Redirect != "/login" {
		redirect = ret.Redirect
	}

	ginx.NewRender(c).Data(CallbackOutput{
		Redirect:     redirect,
		User:         user,
		AccessToken:  ts.AccessToken,
		RefreshToken: ts.RefreshToken,
	}, nil)

}

func (rt *Router) loginRedirectFeiShu(c *gin.Context) {
	redirect := ginx.QueryStr(c, "redirect", "/")

	v, exists := c.Get("userid")
	if exists {
		userid := v.(int64)
		user, err := models.UserGetById(rt.Ctx, userid)
		ginx.Dangerous(err)
		if user == nil {
			ginx.Bomb(200, "user not found")
		}

		if user.Username != "" { // already login
			ginx.NewRender(c).Data(redirect, nil)
			return
		}
	}

	if rt.Sso.FeiShu == nil || !rt.Sso.FeiShu.Enable {
		ginx.NewRender(c).Data("", nil)
		return
	}

	redirect, err := rt.Sso.FeiShu.Authorize(rt.Redis, redirect)
	ginx.Dangerous(err)

	ginx.NewRender(c).Data(redirect, err)
}

func (rt *Router) loginCallbackFeiShu(c *gin.Context) {
	rctx := c.Request.Context()
	code := ginx.QueryStr(c, "code", "")
	state := ginx.QueryStr(c, "state", "")

	ret, err := rt.Sso.FeiShu.Callback(rt.Redis, rctx, code, state)
	if err != nil {
		logx.Errorf(rctx, "sso_callback FeiShu fail. code:%s, state:%s, get ret: %+v. error: %v", code, state, ret, err)
		ginx.NewRender(c).Data(CallbackOutput{}, err)
		return
	}

	user, err := models.UserGet(rt.Ctx, "username=?", ret.Username)
	ginx.Dangerous(err)

	if user != nil {
		if rt.Sso.FeiShu != nil && rt.Sso.FeiShu.FeiShuConfig != nil && rt.Sso.FeiShu.FeiShuConfig.CoverAttributes {
			updatedFields := user.UpdateSsoFields(feishu.SsoTypeName, ret.Nickname, ret.Phone, ret.Email)
			ginx.Dangerous(user.Update(rt.Ctx, "update_at", updatedFields...))
		}
	} else {
		user = new(models.User)
		defaultRoles := []string{}
		defaultUserGroups := []int64{}
		if rt.Sso.FeiShu != nil && rt.Sso.FeiShu.FeiShuConfig != nil {
			defaultRoles = rt.Sso.FeiShu.FeiShuConfig.DefaultRoles
			defaultUserGroups = rt.Sso.FeiShu.FeiShuConfig.DefaultUserGroups
		}

		user.FullSsoFields(feishu.SsoTypeName, ret.Username, ret.Nickname, ret.Phone, ret.Email, defaultRoles)
		ginx.Dangerous(user.Add(rt.Ctx))

		if len(defaultUserGroups) > 0 {
			err = user.AddToUserGroups(rt.Ctx, defaultUserGroups)
			if err != nil {
				logx.Errorf(rctx, "sso feishu add user group error %v %v", ret, err)
			}
		}

	}

	// 与本文件其余失败分支一致：回调统一返回 CallbackOutput + 错误，前端据此提示
	if user.IsDisabled() {
		ginx.NewRender(c).Data(CallbackOutput{}, errors.New(models.ErrUserDisabled))
		return
	}

	// set user login state
	userIdentity := fmt.Sprintf("%d-%s", user.Id, user.Username)
	ts, err := rt.createTokens(rt.HTTP.JWTAuth.SigningKey, userIdentity, user.SessionEpoch)
	ginx.Dangerous(err)
	ginx.Dangerous(rt.createAuth(c.Request.Context(), userIdentity, ts))

	redirect := "/"
	if ret.Redirect != "/login" {
		redirect = ret.Redirect
	}

	ginx.NewRender(c).Data(CallbackOutput{
		Redirect:     redirect,
		User:         user,
		AccessToken:  ts.AccessToken,
		RefreshToken: ts.RefreshToken,
	}, nil)

}

func (rt *Router) loginCallbackOAuth(c *gin.Context) {
	rctx := c.Request.Context()
	code := ginx.QueryStr(c, "code", "")
	state := ginx.QueryStr(c, "state", "")

	ret, err := rt.Sso.OAuth2.Callback(rt.Redis, rctx, code, state)
	if err != nil {
		logx.Debugf(rctx, "sso.callback() get ret %+v error %v", ret, err)
		ginx.NewRender(c).Data(CallbackOutput{}, err)
		return
	}

	user, err := models.UserGet(rt.Ctx, "username=?", ret.Username)
	ginx.Dangerous(err)

	if user != nil {
		if rt.Sso.OAuth2.CoverAttributes {
			updatedFields := user.UpdateSsoFields("oauth2", ret.Nickname, ret.Phone, ret.Email)
			ginx.Dangerous(user.Update(rt.Ctx, "update_at", updatedFields...))
		}
	} else {
		user = new(models.User)
		user.FullSsoFields("oauth2", ret.Username, ret.Nickname, ret.Phone, ret.Email, rt.Sso.OAuth2.DefaultRoles)
		// create user from oauth2
		ginx.Dangerous(user.Add(rt.Ctx))

		defaultTeams := rt.Sso.OAuth2.GetDefaultTeams()
		joinedTeams := make([]int64, 0, len(defaultTeams))
		for _, gid := range defaultTeams {
			if err := models.UserGroupMemberAdd(rt.Ctx, gid, user.Id); err != nil {
				logx.Errorf(rctx, "user:%v UserGroupMemberAdd: %s", user, err)
				continue
			}
			joinedTeams = append(joinedTeams, gid)
		}

		if err := models.UserGroupTouch(rt.Ctx, joinedTeams...); err != nil {
			logx.Errorf(rctx, "user:%v UserGroupTouch: %s", user, err)
		}
	}

	// 与本文件其余失败分支一致：回调统一返回 CallbackOutput + 错误，前端据此提示
	if user.IsDisabled() {
		ginx.NewRender(c).Data(CallbackOutput{}, errors.New(models.ErrUserDisabled))
		return
	}

	// set user login state
	userIdentity := fmt.Sprintf("%d-%s", user.Id, user.Username)
	ts, err := rt.createTokens(rt.HTTP.JWTAuth.SigningKey, userIdentity, user.SessionEpoch)
	ginx.Dangerous(err)
	ginx.Dangerous(rt.createAuth(c.Request.Context(), userIdentity, ts))

	redirect := "/"
	if ret.Redirect != "/login" {
		redirect = ret.Redirect
	}

	ginx.NewRender(c).Data(CallbackOutput{
		Redirect:     redirect,
		User:         user,
		AccessToken:  ts.AccessToken,
		RefreshToken: ts.RefreshToken,
	}, nil)
}

type SsoConfigOutput struct {
	OidcDisplayName     string `json:"oidcDisplayName"`
	CasDisplayName      string `json:"casDisplayName"`
	OauthDisplayName    string `json:"oauthDisplayName"`
	DingTalkDisplayName string `json:"dingTalkDisplayName"`
	FeiShuDisplayName   string `json:"feishuDisplayName"`
}

func (rt *Router) ssoConfigNameGet(c *gin.Context) {
	var oidcDisplayName, casDisplayName, oauthDisplayName, dingTalkDisplayName, feiShuDisplayName string
	if rt.browserOIDCEnabled() {
		oidcDisplayName = rt.Sso.CurrentOIDC().GetDisplayName()
	}

	if rt.Sso.CAS != nil {
		casDisplayName = rt.Sso.CAS.GetDisplayName()
	}

	if rt.Sso.OAuth2 != nil {
		oauthDisplayName = rt.Sso.OAuth2.GetDisplayName()
	}

	if rt.Sso.DingTalk != nil {
		dingTalkDisplayName = rt.Sso.DingTalk.GetDisplayName()
	}

	if rt.Sso.FeiShu != nil {
		feiShuDisplayName = rt.Sso.FeiShu.GetDisplayName()
	}

	ginx.NewRender(c).Data(SsoConfigOutput{
		OidcDisplayName:     oidcDisplayName,
		CasDisplayName:      casDisplayName,
		OauthDisplayName:    oauthDisplayName,
		DingTalkDisplayName: dingTalkDisplayName,
		FeiShuDisplayName:   feiShuDisplayName,
	}, nil)
}

func (rt *Router) ssoConfigGets(c *gin.Context) {
	var ssoConfigs []models.SsoConfig
	lst, err := models.SsoConfigGets(rt.Ctx)
	ginx.Dangerous(err)
	if len(lst) == 0 {
		ginx.NewRender(c).Data(ssoConfigs, nil)
		return
	}

	// TODO: dingTalkExist 为了兼容当前前端配置, 后期单点登陆统一调整后不在预先设置默认内容
	dingTalkExist := false
	feiShuExist := false
	for _, config := range lst {
		var ssoReqConfig models.SsoConfig
		ssoReqConfig.Id = config.Id
		ssoReqConfig.Name = config.Name
		ssoReqConfig.UpdateAt = config.UpdateAt
		switch config.Name {
		case dingtalk.SsoTypeName:
			dingTalkExist = true
			err := json.Unmarshal([]byte(config.Content), &ssoReqConfig.SettingJson)
			ginx.Dangerous(err)
		case feishu.SsoTypeName:
			feiShuExist = true
			err := json.Unmarshal([]byte(config.Content), &ssoReqConfig.SettingJson)
			ginx.Dangerous(err)
		default:
			ssoReqConfig.Content = config.Content
		}

		ssoConfigs = append(ssoConfigs, ssoReqConfig)
	}
	// TODO: dingTalkExist 为了兼容当前前端配置, 后期单点登陆统一调整后不在预先设置默认内容
	if !dingTalkExist {
		var ssoConfig models.SsoConfig
		ssoConfig.Name = dingtalk.SsoTypeName
		ssoConfigs = append(ssoConfigs, ssoConfig)
	}
	if !feiShuExist {
		var ssoConfig models.SsoConfig
		ssoConfig.Name = feishu.SsoTypeName
		ssoConfigs = append(ssoConfigs, ssoConfig)
	}

	ginx.NewRender(c).Data(ssoConfigs, nil)
}

func (rt *Router) ssoConfigUpdate(c *gin.Context) {
	var f models.SsoConfig
	var ssoConfig models.SsoConfig
	ginx.BindJSON(c, &ssoConfig)

	switch ssoConfig.Name {
	case dingtalk.SsoTypeName:
		f.Name = ssoConfig.Name
		setting, err := json.Marshal(ssoConfig.SettingJson)
		ginx.Dangerous(err)
		f.Content = string(setting)
		f.UpdateAt = time.Now().Unix()
		sso, err := f.Query(rt.Ctx)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			ginx.Dangerous(err)
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = f.Create(rt.Ctx)
		} else {
			f.Id = sso.Id
			err = f.Update(rt.Ctx)
		}
		ginx.Dangerous(err)
	case feishu.SsoTypeName:
		f.Name = ssoConfig.Name
		setting, err := json.Marshal(ssoConfig.SettingJson)
		ginx.Dangerous(err)
		f.Content = string(setting)
		f.UpdateAt = time.Now().Unix()
		sso, err := f.Query(rt.Ctx)
		if !errors.Is(err, gorm.ErrRecordNotFound) {
			ginx.Dangerous(err)
		}
		if errors.Is(err, gorm.ErrRecordNotFound) {
			err = f.Create(rt.Ctx)
		} else {
			f.Id = sso.Id
			err = f.Update(rt.Ctx)
		}
		ginx.Dangerous(err)
	default:
		f.Id = ssoConfig.Id
		f.Name = ssoConfig.Name
		f.Content = ssoConfig.Content
		err := f.Update(rt.Ctx)
		ginx.Dangerous(err)
	}

	switch f.Name {
	case "LDAP":
		var config ldapx.Config
		err := toml.Unmarshal([]byte(f.Content), &config)
		ginx.Dangerous(err)
		rt.Sso.LDAP.Reload(config)
	case "OIDC":
		ginx.Dangerous(rt.Sso.ReloadOIDC(f.Content))
	case "CAS":
		var config cas.Config
		err := toml.Unmarshal([]byte(f.Content), &config)
		ginx.Dangerous(err)
		rt.Sso.CAS.Reload(config)
	case "OAuth2":
		var config oauth2x.Config
		err := toml.Unmarshal([]byte(f.Content), &config)
		ginx.Dangerous(err)
		rt.Sso.OAuth2.Reload(config)
	case dingtalk.SsoTypeName:
		var config dingtalk.Config
		err := json.Unmarshal([]byte(f.Content), &config)
		ginx.Dangerous(err)
		if rt.Sso.DingTalk == nil {
			rt.Sso.DingTalk = dingtalk.New(config)
		}
		rt.Sso.DingTalk.Reload(config)
	case feishu.SsoTypeName:
		var config feishu.Config
		err := json.Unmarshal([]byte(f.Content), &config)
		ginx.Dangerous(err)
		if rt.Sso.FeiShu == nil {
			rt.Sso.FeiShu = feishu.New(config)
		}
		rt.Sso.FeiShu.Reload(config)
	}

	ginx.NewRender(c).Message(nil)
}

type RSAConfigOutput struct {
	OpenRSA      bool
	RSAPublicKey string
}

func (rt *Router) rsaConfigGet(c *gin.Context) {
	publicKey := ""
	if len(rt.HTTP.RSA.RSAPublicKey) > 0 {
		publicKey = base64.StdEncoding.EncodeToString(rt.HTTP.RSA.RSAPublicKey)
	}
	ginx.NewRender(c).Data(RSAConfigOutput{
		OpenRSA:      rt.HTTP.RSA.OpenRSA,
		RSAPublicKey: publicKey,
	}, nil)
}
