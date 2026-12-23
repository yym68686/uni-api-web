// Only a console HTTP 401 stops the timer. A source can be unavailable or
// require a fresh login while the viewer's console session remains valid.
export function sessionExpired(error: unknown) {
  return error instanceof Error && "status" in error && error.status === 401;
}

// Auxiliary reads can be large. Leave a quiet interval after failures,
// while letting an explicit user refresh bypass the pause.
export function observationPoll(error: unknown, normal = 15_000) {
  if (sessionExpired(error)) return false;
  return error ? 60_000 : normal;
}
