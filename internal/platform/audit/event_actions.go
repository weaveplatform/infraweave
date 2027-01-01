package audit

// The actions of changes that no operation of the API makes: what people do
// in a chat channel, what a chat system, an identity provider or a browser
// sends, and what an operator does.
const (
	IdentityProviderEnable       = "identity_provider.enable"
	MemberMerge                  = "member.merge"
	OrganizationBreakGlassDelete = "organization.break_glass_delete"
	OrganizationBreakGlassSet    = "organization.break_glass_set"
	OrganizationBreakGlassSignIn = "organization.break_glass_sign_in"
	OrganizationCreate           = "organization.create"
	OrganizationDelete           = "organization.delete"
	PolicyEvidenceRead           = "policy_evidence.read"
	SCIMGroupCreate              = "scim_group.create"
	SCIMGroupDelete              = "scim_group.delete"
	SCIMGroupUpdate              = "scim_group.update"
	SCIMUserCreate               = "scim_user.create"
	SCIMUserDelete               = "scim_user.delete"
	SCIMUserUpdate               = "scim_user.update"
	SecurityKeyCreate            = "security_key.create"
	SlackIntegrationConnect      = "slack_integration.connect"
	StackChatSubscribe           = "stack.chat_subscribe"
	StackChatUnsubscribe         = "stack.chat_unsubscribe"
	TeamsIntegrationConnect      = "teams_integration.connect"
)
