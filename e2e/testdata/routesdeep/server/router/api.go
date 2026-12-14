package router

import "github.com/gin-gonic/gin"

func handle(*gin.Context) {}

// Routes declares the API: repo is redeclared in a nested block, as a group of repoBase.
func Routes(e *gin.RouterGroup) {
	apiBase := e.Group("/api")
	{
		repo := apiBase.Group("/repos")
		{
			repo.GET("", handle)
			repoBase := repo.Group("/:repo_id")
			{
				repo := repoBase.Group("")
				{
					repo.GET("", handle)
					repo.GET("/cron", handle)
					repo.DELETE("/cron/:cron", handle)
				}
			}
			repo.POST("/repair", handle)
		}
	}
}
