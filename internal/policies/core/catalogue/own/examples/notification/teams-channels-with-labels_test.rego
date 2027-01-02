package infraweave_test

import data.infraweave

update(labels, type) := {"run_updated": {"stack": {"labels": labels}, "run": {"type": type}}}

test_each_label_names_a_channel if {
	infraweave.teams == {{"channel_id": "19:a@thread.tacv2"}, {"channel_id": "19:b@thread.tacv2"}} with input as update(["teams:19:a@thread.tacv2", "teams:19:b@thread.tacv2"], "TRACKED")
}

test_other_labels_name_none if {
	count(infraweave.teams) == 0 with input as update(["slack:C12345678", "teamsXYZ:19:a@thread.tacv2"], "TRACKED")
}

test_a_proposed_run_is_not_sent if {
	count(infraweave.teams) == 0 with input as update(["teams:19:a@thread.tacv2"], "PROPOSED")
}
