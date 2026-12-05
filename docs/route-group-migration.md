# Route group migration

Audit before converting inherited routes. A group can be bound to a Key in the
public directory and still be inherited: `legacy_key_id` describes how its
routes are resolved; `source_key_id` is display metadata, not a permission.

```sh
node scripts/audit-route-group-migration.mjs <gateway-admin-seed.yaml> <https-gateway-origin> <report.json>
```

This uses read-only endpoints and compares the live directory, caller model
listing, and live configuration against an explicit-group projection. The
report omits raw credentials and Key IDs. Give it an unused destination. An
empty candidate list is expected when all inherited groups still depend on
dynamic membership, including implicit `provider/*` rules for Key-owned imports.
Equal present-day membership is not proof that future imports, scheduling,
or nested Key limits will be preserved by freezing the group.

For already independent groups, a Key's batch and automation updates and
rollback all use the group bound to that Key and model. A single-Key operation
refuses shared groups; modify a shared group explicitly after reviewing its
consumers. The retained/managed snapshot includes the group for startup
recovery. Inherited rules are kept until dynamic membership and request
semantics can be migrated without changing behavior.

Before a production pilot, require equivalence and test a revision-guarded
rollback to inheritance. An explicit null assignment is **not** a rollback:
it revokes the model. Do not restore a stale whole-source snapshot over
unrelated changes. Remove legacy readers and writers only after checking
the live directory, automation tasks and rollback records, and startup
configuration together.
