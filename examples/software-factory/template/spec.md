# split_cents

`split_cents(total, weights)` splits an amount in cents by integer weights.

- The parts always add up to `total`.
- Each part is `floor(total * w / sum(weights))`.
- Leftover cents go to the **first** parts, one cent each, in order.
- `split_cents(100, [1, 1, 1])` returns `[34, 33, 33]`.
- Weights are positive integers. `total` is a non-negative integer.
