@cloud-credential-federation @run-credentials @target:deployed
Feature: Runs reach each cloud's relying parties on every credential issuing path
  A run is handed a cloud credential on one of three credential issuing
  paths: an OIDC token infraweave issues, which the cloud exchanges; a
  cloud role the server assumes with its own identity; or a cloud role the
  run's worker assumes with its pool's launcher identity. Each scenario
  names its credential issuing path with @credential-issuing-path:, the
  cloud of the pool its run is placed on with @worker-pool-cloud:, and the
  cloud whose relying party it reaches with @run-deploys-into-cloud:, so
  every combination of the three is one scenario that a granted run
  proves by the value it reads and a refused twin proves by its refusal.
  On the process target the clouds are the fakes; on a cloud hosting
  environment they are the relying parties the deployment manifest's
  relyingParties section names.
