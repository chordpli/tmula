// Package verdict turns the raw requests of one run into the answer the user
// came for: which step of the journey broke first, at what load, and whether
// the load or a plain bug caused it.
//
// The method is an A/B/A comparison, the same reversal design used to show that
// one condition causes an effect:
//
//	alone  -> one visitor at a time walks the journey
//	crowd  -> the load climbs
//	replay -> the journeys that failed are walked again, one at a time
//
// A step that works alone, breaks in the crowd and works alone again was broken
// by load. A step that also fails alone has a bug. The package never guesses:
// when the two rates cannot be told apart with the traffic that was sent, the
// answer is "unclear" together with how many more tries would settle it.
//
// Everything here is a pure function over observations, so the statistics are
// tested by simulation without a server.
package verdict
