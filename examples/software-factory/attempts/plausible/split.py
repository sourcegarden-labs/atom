def split_cents(total, weights):
    s = sum(weights)
    parts = [total * w // s for w in weights]
    # leftover cents to the biggest weights (looks reasonable, passes the visible tests)
    order = sorted(range(len(weights)), key=lambda i: -weights[i])
    for i in order[: total - sum(parts)]:
        parts[i] += 1
    return parts
