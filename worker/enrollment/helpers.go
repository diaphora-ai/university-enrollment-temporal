package enrollment

var itemOffice = map[string]string{"transcript": "Registrar", "financial_aid": "Financial Aid", "orientation": "Orientation", "census": "Registrar"}

// Demo: every office posts to one Slack channel (by id).
var officeChannel = map[string]string{"Registrar": "C0B7MF1SE6B", "Financial Aid": "C0B7MF1SE6B", "Orientation": "C0B7MF1SE6B"}

//Date math and the Slack button builders
