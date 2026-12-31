// Package hostedchatservices is the hosted-chat-services infrastructure: the
// chat-service-integration capability profile run against one real chat
// service, which --chat-service names by the suffix of its @chat-service:
// tag. A service is a package that implements Service and is registered in
// infraweave-lab's Registry; this package holds what every service shares.
//
// RunSuite requires the service's settings and asks the service about them,
// removes what an earlier run left there, opens the service, serves its relay
// on loopback beside the Docker services, runs the gherkin feature scenarios
// tagged for the service, and on every exit closes the service, removes what
// the run left there and removes the Docker services. A service without a
// licence skips the run. The relay ends with the process, so Up and Attach
// refuse, and Down in another process removes what is left without it.
//
// The settings reach the service and this process alone: the commands a run
// starts are started without them. What the run prints has them replaced,
// and so has every file it leaves, once it ends.
//
// # Input and output
//
// The run's environment holds the settings each service declares. The run
// directory receives chat.json, which names the service for Down;
// result.json; cleanup.json, whose chat section counts what was deleted;
// and the Docker services' records. In GitHub Actions the settings and what
// the service names itself by are printed as log masks.
//
// # Dependencies
//
// localdockerservices for the services beside the relay, acceptancerun for
// the run itself, evidence and journal for its records, and test/lab's
// deployment, capabilityprofile and chatlive.
package hostedchatservices
