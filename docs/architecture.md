# Architecture & Database Topologies (`kenya-payments`)

`kenya-payments` supports:
1. **Shared App DB (`SharedSQLDB` + `TablePrefix: "kp_"`)**: Safely coexists with `orders`, `bookings`, and `caregivers` tables inside PostgreSQL, MySQL, or SQLite.
2. **Dedicated Payments DB (`Dialect` + `DSN`)**: Isolates financial ledgers in a separate SQL database or PostgreSQL schema (`SchemaName`).
3. **Hybrid Split Audit DB (`AuditDBDialect` + `AuditDBDSN`)**: Isolates immutable `audit_audit_log` rows via `store.SplitStore`.
4. **NoSQL / Memory (`store/nosql`)**: Document persistence adapter or `NewMemoryStore()`.
