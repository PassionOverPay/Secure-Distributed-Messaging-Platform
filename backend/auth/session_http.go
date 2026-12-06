package auth

import (
	"context"
	"net/http"
	"strings"
)

type principalContextKey struct{}

func PrincipalFromContext(ctx context.Context) (Principal, bool) {
	principal, ok := ctx.Value(principalContextKey{}).(Principal)
	return principal, ok
}

func (s *Service) AuthenticationMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		scheme, token, ok := strings.Cut(r.Header.Get("Authorization"), " ")
		if !ok || !strings.EqualFold(scheme, "Bearer") || strings.TrimSpace(token) == "" ||
			strings.ContainsAny(strings.TrimSpace(token), " \t\r\n") {
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}

		principal, err := s.AuthenticateAccessToken(r.Context(), strings.TrimSpace(token))
		if err != nil {
			if err == ErrUnavailable {
				http.Error(w, "authentication temporarily unavailable", http.StatusServiceUnavailable)
				return
			}
			http.Error(w, "authentication required", http.StatusUnauthorized)
			return
		}
		ctx := context.WithValue(r.Context(), principalContextKey{}, principal)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}
