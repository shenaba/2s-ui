package api

import (
	"errors"
	"strconv"

	"github.com/gin-gonic/gin"
)

func (a *ApiService) ExportOpenVPNProfile(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	id, err := strconv.ParseUint(c.PostForm("id"), 10, strconv.IntSize)
	username := c.PostForm("username")
	if err != nil || id == 0 || username == "" {
		jsonMsg(c, "", errors.New("select an OpenVPN endpoint and user"))
		return
	}
	host, err := a.canonicalHost(c)
	if err != nil {
		jsonMsg(c, "", errors.New("could not determine the panel hostname"))
		return
	}
	profile, err := a.EndpointService.GetOpenVPNProfile(uint(id), username, host)
	jsonObj(c, profile, err)
}
