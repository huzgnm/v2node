package limiter

import (
	"errors"
	"strings"
	"sync"
	"time"

	panel "github.com/wyx2685/v2node/api/v2board"
	"github.com/wyx2685/v2node/common/format"
	"github.com/wyx2685/v2node/common/rate"
)

var limitLock sync.RWMutex
var limiter map[string]*Limiter

func Init() {
	limitLock.Lock()
	defer limitLock.Unlock()
	limiter = map[string]*Limiter{}
}

// A device belongs to a user. Different users can share a public IP.
type devices map[int]map[string]struct{}

type Limiter struct {
	Nodetype   string
	SpeedLimit int

	// Serialize admission with panel updates and the reporting interval change.
	// No network I/O or rate-limit waiting is performed under this lock.
	mu               sync.Mutex
	users            map[string]*UserLimitInfo
	online, previous devices
	alive            map[int]int
}

type UserLimitInfo struct {
	UID               int
	SpeedLimit        int
	DeviceLimit       int
	DynamicSpeedLimit int
	ExpireTime        int64
	bucket            *rate.DynamicBucket
	bucketRate        int64
}

func AddLimiter(nodetype string, tag string, users []panel.UserInfo, aliveList map[int]int) *Limiter {
	l := &Limiter{
		Nodetype: nodetype,
		users:    make(map[string]*UserLimitInfo, len(users)),
		online:   make(devices),
		alive:    aliveList,
	}
	l.UpdateUser(tag, users, nil, nil)
	limitLock.Lock()
	limiter[tag] = l
	limitLock.Unlock()
	return l
}

func GetLimiter(tag string) (info *Limiter, err error) {
	limitLock.RLock()
	info, ok := limiter[tag]
	limitLock.RUnlock()
	if !ok {
		return nil, errors.New("not found")
	}
	return info, nil
}

func DeleteLimiter(tag string) {
	limitLock.Lock()
	delete(limiter, tag)
	limitLock.Unlock()
}

// UpdateAliveList takes ownership of the latest snapshot from the panel.
func (l *Limiter) UpdateAliveList(alive map[int]int) {
	l.mu.Lock()
	l.alive = alive
	l.mu.Unlock()
}

func (l *Limiter) UpdateUser(tag string, added, deleted, modified []panel.UserInfo) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for _, u := range deleted {
		delete(l.users, format.UserTag(tag, u.Uuid))
		delete(l.online, u.Id)
		delete(l.alive, u.Id)
	}
	for _, u := range modified {
		if info := l.users[format.UserTag(tag, u.Uuid)]; info != nil {
			info.SpeedLimit = u.SpeedLimit
			info.DeviceLimit = u.DeviceLimit
			info.updateBucket(l.SpeedLimit)
		}
	}
	for _, u := range added {
		l.users[format.UserTag(tag, u.Uuid)] = &UserLimitInfo{UID: u.Id, SpeedLimit: u.SpeedLimit, DeviceLimit: u.DeviceLimit}
	}
}

func (l *Limiter) UpdateDynamicSpeedLimit(tag, uuid string, limit int, expire time.Time) error {
	l.mu.Lock()
	defer l.mu.Unlock()
	info := l.users[format.UserTag(tag, uuid)]
	if info == nil {
		return errors.New("not found")
	}
	info.DynamicSpeedLimit = limit
	info.ExpireTime = expire.Unix()
	info.updateBucket(l.SpeedLimit)
	return nil
}

// Keep the same bucket for concurrent connections, including existing writers
// when the panel changes a limit. Only allocate on a change of effective rate.
func (u *UserLimitInfo) updateBucket(nodeLimit int) *rate.DynamicBucket {
	if u.ExpireTime != 0 && u.ExpireTime <= time.Now().Unix() {
		u.DynamicSpeedLimit = 0
		u.ExpireTime = 0
	}
	limit := determineSpeedLimit(u.SpeedLimit, u.DynamicSpeedLimit)
	bytesPerSec := int64(determineSpeedLimit(nodeLimit, limit)) * 1000000 / 8
	if bytesPerSec != u.bucketRate {
		if u.bucket != nil {
			u.bucket.Update(bytesPerSec)
		} else if bytesPerSec > 0 {
			u.bucket = rate.NewDynamicBucket(bytesPerSec)
		}
		u.bucketRate = bytesPerSec
	}
	if bytesPerSec <= 0 {
		return nil
	}
	return u.bucket
}

func (l *Limiter) CheckLimit(taguuid string, ip string, noUDPsource bool) (*rate.DynamicBucket, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	u := l.users[taguuid]
	if u == nil {
		return nil, true
	}
	if noUDPsource || l.Nodetype == "hysteria2" || l.Nodetype == "tuic" {
		ip = strings.TrimPrefix(ip, "::ffff:")
		ips := l.online[u.UID]
		if _, seen := ips[ip]; !seen {
			if _, known := l.previous[u.UID][ip]; !known && u.DeviceLimit > 0 && l.alive[u.UID] >= u.DeviceLimit {
				return nil, true
			}
			if ips == nil {
				ips = make(map[string]struct{})
				l.online[u.UID] = ips
			}
			ips[ip] = struct{}{}
		}
	}
	return u.updateBucket(l.SpeedLimit), false
}

func (l *Limiter) GetOnlineDevice() (*[]panel.OnlineUser, error) {
	// Once rotated, the previous interval is immutable. Build the report without
	// holding up new connections, even on nodes with many online devices.
	l.mu.Lock()
	snapshot := l.online
	l.previous = snapshot
	l.online = make(devices, len(snapshot))
	l.mu.Unlock()

	online := make([]panel.OnlineUser, 0, len(snapshot))
	for uid, ips := range snapshot {
		for ip := range ips {
			online = append(online, panel.OnlineUser{UID: uid, IP: ip})
		}
	}
	return &online, nil
}

type UserIpList struct {
	Uid    int      `json:"Uid"`
	IpList []string `json:"Ips"`
}
