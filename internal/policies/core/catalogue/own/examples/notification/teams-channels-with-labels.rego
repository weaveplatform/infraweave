package infraweave

# A label such as teams:19:0123456789abcdef@thread.tacv2 names a channel. The
# channel's ID holds a colon itself, so only the prefix is removed.
teams_channels contains channel if {
	some label in input.run_updated.stack.labels
	startswith(label, "teams:")
	channel := trim_prefix(label, "teams:")
}

teams contains {"channel_id": channel} if {
	input.run_updated.run.type == "TRACKED"
	some channel in teams_channels
}

sample := true
