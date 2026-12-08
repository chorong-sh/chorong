package quotapace

import (
	"fmt"
	"time"
)

// Shape weights a plan line by time of week in the plan's time zone. The
// line climbs at a speed proportional to Day on weekdays from DayStart to
// DayEnd, to Night on other weekday hours, and to Weekend on Saturday and
// Sunday. It still runs from Baseline to Target; only the path changes.
type Shape struct {
	DayStart string  `json:"dayStart"`
	DayEnd   string  `json:"dayEnd"`
	Day      float64 `json:"day"`
	Night    float64 `json:"night"`
	Weekend  float64 `json:"weekend"`
}

// ShapeFromSplit turns shares of a week's budget (weekday day, weekday
// night, weekend) into per-hour weights for weekday days from dayStart to
// dayEnd ("HH:MM", dayStart before dayEnd).
func ShapeFromSplit(dayStart, dayEnd string, day, night, weekend float64) (Shape, error) {
	s := Shape{DayStart: dayStart, DayEnd: dayEnd}
	from, to, err := s.dayMinutes()
	if err != nil {
		return Shape{}, err
	}
	if day < 0 || night < 0 || weekend < 0 || day+night+weekend <= 0 {
		return Shape{}, fmt.Errorf("split %g,%g,%g: shares must be >= 0 and not all 0", day, night, weekend)
	}
	dayHours := 5 * float64(to-from) / 60
	s.Day, s.Night, s.Weekend = day/dayHours, night/(5*24-dayHours), weekend/48
	return s, nil
}

func (s Shape) dayMinutes() (from, to int, err error) {
	a, errA := time.Parse("15:04", s.DayStart)
	b, errB := time.Parse("15:04", s.DayEnd)
	if errA != nil || errB != nil {
		return 0, 0, fmt.Errorf("day %s-%s: want HH:MM-HH:MM", s.DayStart, s.DayEnd)
	}
	from, to = a.Hour()*60+a.Minute(), b.Hour()*60+b.Minute()
	if from >= to {
		return 0, 0, fmt.Errorf("day %s-%s: start must be before end", s.DayStart, s.DayEnd)
	}
	return from, to, nil
}

// weightSince sums weight times hours from a to b, walking the segments
// between local midnights, day starts, and day ends.
func (s Shape) weightSince(a, b time.Time, loc *time.Location) float64 {
	from, to, err := s.dayMinutes()
	if err != nil {
		return b.Sub(a).Hours() // ponytail: unreadable shape falls back to a straight line
	}
	sum := 0.0
	for cur := a; cur.Before(b); {
		l := cur.In(loc)
		midnight := time.Date(l.Year(), l.Month(), l.Day(), 0, 0, 0, 0, loc)
		next := midnight.AddDate(0, 0, 1)
		w := s.Weekend
		if wd := l.Weekday(); wd != time.Saturday && wd != time.Sunday {
			dayFrom, dayTo := midnight.Add(time.Duration(from)*time.Minute), midnight.Add(time.Duration(to)*time.Minute)
			switch {
			case l.Before(dayFrom):
				w, next = s.Night, dayFrom
			case l.Before(dayTo):
				w, next = s.Day, dayTo
			default:
				w = s.Night
			}
		}
		if next.After(b) {
			next = b
		}
		sum += w * next.Sub(cur).Hours()
		cur = next
	}
	return sum
}

func (p Plan) shapedOnTrack(t time.Time) float64 {
	switch {
	case !t.After(p.BaselineAt):
		return min(Limit, p.Baseline)
	case !t.Before(p.ResetsAt):
		return min(Limit, p.Target)
	}
	loc, err := p.Location()
	if err != nil {
		loc = time.UTC
	}
	total := p.Shape.weightSince(p.BaselineAt, p.ResetsAt, loc)
	if total <= 0 {
		return min(Limit, p.Baseline)
	}
	return min(Limit, p.Baseline+(p.Target-p.Baseline)*p.Shape.weightSince(p.BaselineAt, t, loc)/total)
}
