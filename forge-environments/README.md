# forge-environments

Manage rented compute environments across pluggable vendors alongside native
forge repository environments.

- [Library](library/): shared broker for stable and on-demand segments,
  automatic expiration reclamation, Daytona on-demand provider (lifecycle,
  remote workloads, temporary signed demos) and native repository environments
  through [forge-connector](../forge-connector/).
- [Service](service/): authenticated REST and gRPC service from one protobuf
  definition, durable file storage and background expiration cleanup.

## Segments and scope

- **On-demand** rented resources support an optional future expiration deadline
  and automatic cleanup of rentals and temporary demo access, suited to CI runs,
  AI agent builds/tests and temporary browser demos.
- **Stable** rented resources share the same create, inspect, stop, restart and
  delete lifecycle without automatic expiration.
- **Native repository environments** are forge-owned deployment targets scoped
  by connector source and repository; they are kept distinct from rented
  compute.

[MIT](../LICENSE)
