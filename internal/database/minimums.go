package database

import "encoding/json"

// SetDeploymentBeyond records what a deployment gives its containers beyond
// each stricter security profile, by the profile's name. A compose file is
// only known once a deploy has resolved it.
func (db *DB) SetDeploymentBeyond(id int64, beyond map[string][]string) error {
	data, err := json.Marshal(beyond)
	if err != nil {
		return err
	}
	_, err = db.Exec(`UPDATE deployments SET beyond = ? WHERE id = ?`, string(data), id)
	return err
}

// GetDeploymentBeyond is what SetDeploymentBeyond recorded; nil when it
// didn't, as for a deployment from before there were minimums.
func (db *DB) GetDeploymentBeyond(id int64) (map[string][]string, error) {
	var data string
	if err := db.QueryRow(`SELECT beyond FROM deployments WHERE id = ?`, id).Scan(&data); err != nil || data == "" {
		return nil, err
	}
	var beyond map[string][]string
	return beyond, json.Unmarshal([]byte(data), &beyond)
}
