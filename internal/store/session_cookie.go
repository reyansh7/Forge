package store

// SessionCookieName is the dashboard's login cookie. The API sets it, and the
// proxy must strip it from requests to deployed apps, so both read it here.
const SessionCookieName = "forge_session"
