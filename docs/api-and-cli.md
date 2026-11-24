# CLI & HTTP REST API Reference (`kenya-payments`)

- `kenya-payments routes [--category ...]`
- `kenya-payments migrate --db-dialect sqlite --db-dsn payments.db --table-prefix kp_`
- `kenya-payments stk-push --phone 0712345678 --order ORD-1 --amount-cents 150000`
- `kenya-payments trial-balance --db-dialect sqlite --db-dsn payments.db --tenant gck`
- `kenya-payments verify [--db-dialect sqlite --db-dsn payments.db]`
- `kenya-payments serve --addr :8093 [--db-dialect sqlite --db-dsn payments.db]`
