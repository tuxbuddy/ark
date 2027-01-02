package cmdb

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"time"

	"github.com/oekit/logx"
	"gorm.io/gorm"
)

// AllowDemoWebhooks is set before serving the isolated in-memory demo.
func (s *Store) AllowDemoWebhooks() { s.allowLoopbackWebhook = true }

func (s *Store) publicDestination(ip netip.Addr) bool {
	ip = ip.Unmap()
	if s.allowLoopbackWebhook {
		return ip.IsLoopback()
	}
	if !ip.IsGlobalUnicast() || ip.IsPrivate() || ip.IsLoopback() || ip.Zone() != "" {
		return false
	}
	for _, cidr := range []string{"0.0.0.0/8", "100.64.0.0/10", "192.0.0.0/24", "198.18.0.0/15", "240.0.0.0/4", "64:ff9b::/96", "2002::/16"} {
		if netip.MustParsePrefix(cidr).Contains(ip) {
			return false
		}
	}
	return true
}
func (s *Store) webhookTarget(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	invalid := Bad("订阅地址须为公网 HTTPS 地址，演示环境仅支持本机回环地址")
	if err != nil || u.Hostname() == "" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || strings.ContainsAny(raw, "\\\r\n") {
		return nil, invalid
	}
	ip, ipErr := netip.ParseAddr(u.Hostname())
	if ipErr == nil && !s.publicDestination(ip) {
		return nil, invalid
	}
	if s.allowLoopbackWebhook {
		if ipErr != nil || (u.Scheme != "http" && u.Scheme != "https") {
			return nil, invalid
		}
	} else if u.Scheme != "https" || (u.Port() != "" && u.Port() != "443") {
		return nil, invalid
	}
	return u, nil
}

// Check the address at dial time and connect to the checked IP directly.
// Do not forward event data or secrets to redirects or a configured proxy.
func (s *Store) dialWebhook(ctx context.Context, network, addr string) (net.Conn, error) {
	h, p, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", h)
	if err != nil {
		return nil, err
	}
	for _, ip := range ips {
		if !s.publicDestination(ip) {
			continue
		}
		conn, e := (&net.Dialer{Timeout: 3 * time.Second}).DialContext(ctx, network, net.JoinHostPort(ip.String(), p))
		if e == nil {
			return conn, nil
		}
	}
	return nil, errors.New("no allowed reachable webhook address")
}

func (s *Store) sendWebhook(ctx context.Context, client *http.Client, row *CIEventOutbox, sub *CISubscription) bool {
	target, err := s.webhookTarget(sub.URL)
	if err != nil {
		return false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, target.String(), strings.NewReader(row.PayloadJSON))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Ark-Event", row.EventType)
	req.Header.Set("Idempotency-Key", fmt.Sprintf("ark-%d-%d", row.SubscriptionID, row.ID))
	if sub.Secret != "" {
		req.Header.Set("X-Ark-Secret", sub.Secret)
	}
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode >= 200 && res.StatusCode < 300
}

// DispatchOnce leases each row immediately before sending. A crashed worker
// leaves an expiring lease. Retries preserve the same delivery key.
func (s *Store) DispatchOnce(ctx context.Context) (int, error) {
	db := s.db.WithContext(ctx)
	var rows []CIEventOutbox
	if err := db.Where("status IN ? AND next_attempt_at <= ?", []string{"pending", "sending"}, time.Now().UTC()).Order("id").Limit(50).Find(&rows).Error; err != nil {
		return 0, err
	}
	client := &http.Client{Timeout: 5 * time.Second, Transport: &http.Transport{DialContext: s.dialWebhook, DisableKeepAlives: true}, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	delivered := 0
	for i := range rows {
		row := &rows[i]
		now := time.Now().UTC()
		claim := db.Model(&CIEventOutbox{}).Where("id=? AND status IN ? AND attempts=? AND next_attempt_at <= ?", row.ID, []string{"pending", "sending"}, row.Attempts, now).Updates(map[string]any{"status": "sending", "attempts": row.Attempts + 1, "next_attempt_at": now.Add(30 * time.Second)})
		if claim.Error != nil {
			return delivered, claim.Error
		}
		if claim.RowsAffected == 0 {
			continue
		}
		var sub CISubscription
		err := db.First(&sub, row.SubscriptionID).Error
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return delivered, err
		}
		result := map[string]any{"status": "failed"}
		if err == nil && sub.Enabled {
			if s.sendWebhook(ctx, client, row, &sub) {
				result["status"] = "delivered"
				result["delivered_at"] = time.Now().UTC()
				delivered++
			} else if row.Attempts+1 < 10 {
				result["status"] = "pending"
				result["next_attempt_at"] = time.Now().UTC().Add(time.Duration(1<<min(row.Attempts+1, 6)) * time.Second)
			}
		}
		if err := db.Model(&CIEventOutbox{}).Where("id=? AND status=? AND attempts=?", row.ID, "sending", row.Attempts+1).Updates(result).Error; err != nil {
			return delivered, err
		}
	}
	return delivered, nil
}

func (s *Store) DispatchLoop(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = 5 * time.Second
	}
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			if _, err := s.DispatchOnce(ctx); err != nil && ctx.Err() == nil {
				logx.Error("webhook dispatch failed", "error", err)
			}
		}
	}
}
