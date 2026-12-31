module github.com/weaveplatform/infraweave

go 1.27.4

require (
	github.com/jackc/pgx/v5 v5.0.0
	github.com/microsoftgraph/msgraph-sdk-go v0.0.0
)

replace github.com/jackc/pgx/v5 => ./stub/pgx

replace github.com/microsoftgraph/msgraph-sdk-go => ./stub/msgraph
