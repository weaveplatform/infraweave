target "server" {
  context    = "dist"
  dockerfile = lower("cwd://deploy/server.Dockerfile")
}
