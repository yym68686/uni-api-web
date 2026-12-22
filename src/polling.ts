// Only a console HTTP 401 stops the timer. A source can be unavailable or
// require a fresh login while the viewer's console session remains valid.
export function sessionExpired(error: unknown) {
  return error instanceof Error && "status" in error && error.status === 401;
}
