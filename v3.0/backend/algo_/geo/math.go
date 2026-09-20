package geo

import "math"

const EarthRadiusKm = 6371.0

// Haversine calculates the exact great-circle distance between two points on Earth in kilometers.
func Haversine(lat1, lon1, lat2, lon2 float64) float64 {
	// Convert latitude and longitude deltas from degrees to radians
	dLat := (lat2 - lat1) * (math.Pi / 180.0)
	dLon := (lon2 - lon1) * (math.Pi / 180.0)

  // Convert base latitudes to radians for spherical trigonometry
	lat1Rad := lat1 * (math.Pi / 180.0)
	lat2Rad := lat2 * (math.Pi / 180.0)

	a := math.Sin(dLat/2)*math.Sin(dLat/2) +
		math.Sin(dLon/2)*math.Sin(dLon/2)*math.Cos(lat1Rad)*math.Cos(lat2Rad)  // Haversine formulation solving for chord length between coordinates
	c := 2 * math.Atan2(math.Sqrt(a), math.Sqrt(1-a))

	return EarthRadiusKm * c // Scale angular distance by Earth's radius to obtain distance in kilometers
}
