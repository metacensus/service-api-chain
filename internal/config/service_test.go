package config

import "testing"

var serviceBase = map[string]string{
	"FABRIC_PEER_ENDPOINT": "peer.example:7051",
	"FABRIC_PEER_TLS_CA":   "/certs/ca.pem",
	"FABRIC_MSP_ID":        "Org1MSP",
	"FABRIC_CERT":          "/id/cert.pem",
	"FABRIC_KEY":           "/id/key.pem",
	"FABRIC_CHAINCODE":     "store",
	"ALLOWED_ORIGINS":      "https://app.example",
}

func TestLoadService(t *testing.T) {
	tests := []struct {
		name     string
		override map[string]string
		want     Service
		problems []string
	}{
		{
			name: "success - defaults the port",
			want: Service{Port: defaultPort, Fabric: Fabric{
				PeerEndpoint: "peer.example:7051", PeerTLSCAFile: "/certs/ca.pem",
				MSPID: "Org1MSP", CertFile: "/id/cert.pem", KeyFile: "/id/key.pem",
				Chaincode: "store",
			}, AllowedOrigins: []string{"https://app.example"}},
		},
		{
			name:     "success - explicit port, authority and trimmed values",
			override: map[string]string{"PORT": "8080", "FABRIC_PEER_AUTHORITY": "peer0.org1", "FABRIC_CHAINCODE": " store "},
			want: Service{Port: 8080, Fabric: Fabric{
				PeerEndpoint: "peer.example:7051", PeerTLSCAFile: "/certs/ca.pem", PeerAuthority: "peer0.org1",
				MSPID: "Org1MSP", CertFile: "/id/cert.pem", KeyFile: "/id/key.pem",
				Chaincode: "store",
			}, AllowedOrigins: []string{"https://app.example"}},
		},
		{
			name:     "success - plaintext only when asked for",
			override: map[string]string{"FABRIC_PEER_TLS_CA": "", "FABRIC_PEER_PLAINTEXT": "1"},
			want: Service{Port: defaultPort, Fabric: Fabric{
				PeerEndpoint: "peer.example:7051",
				MSPID:        "Org1MSP", CertFile: "/id/cert.pem", KeyFile: "/id/key.pem",
				Chaincode: "store",
			}, AllowedOrigins: []string{"https://app.example"}},
		},
		{
			name:     "success - several origins",
			override: map[string]string{"ALLOWED_ORIGINS": "https://a.example, http://localhost:5173"},
			want: Service{Port: defaultPort, Fabric: Fabric{
				PeerEndpoint: "peer.example:7051", PeerTLSCAFile: "/certs/ca.pem",
				MSPID: "Org1MSP", CertFile: "/id/cert.pem", KeyFile: "/id/key.pem",
				Chaincode: "store",
			}, AllowedOrigins: []string{"https://a.example", "http://localhost:5173"}},
		},
		{
			name:     "error - origins missing",
			override: map[string]string{"ALLOWED_ORIGINS": ""},
			problems: []string{"ALLOWED_ORIGINS is required"},
		},
		{
			name:     "error - origin with a path",
			override: map[string]string{"ALLOWED_ORIGINS": "https://a.example/x"},
			problems: []string{"ALLOWED_ORIGINS entry"},
		},
		{
			name:     "error - no CA and no plaintext opt-in",
			override: map[string]string{"FABRIC_PEER_TLS_CA": ""},
			problems: []string{"FABRIC_PEER_TLS_CA is required"},
		},
		{
			name:     "error - CA and plaintext together",
			override: map[string]string{"FABRIC_PEER_PLAINTEXT": "1"},
			problems: []string{"contradict"},
		},
		{
			name:     "error - endpoint without a port",
			override: map[string]string{"FABRIC_PEER_ENDPOINT": "peer.example"},
			problems: []string{"FABRIC_PEER_ENDPOINT must be host:port"},
		},
		{
			name:     "error - bad port",
			override: map[string]string{"PORT": "70000"},
			problems: []string{"PORT must be a port"},
		},
		{
			name:     "error - unparseable port",
			override: map[string]string{"PORT": "no"},
			problems: []string{"PORT must be a port"},
		},
		{
			name: "error - everything missing is reported at once",
			override: map[string]string{
				"FABRIC_PEER_ENDPOINT": "", "FABRIC_PEER_TLS_CA": "", "FABRIC_MSP_ID": "",
				"FABRIC_CERT": "", "FABRIC_KEY": "", "FABRIC_CHAINCODE": "", "ALLOWED_ORIGINS": "",
			},
			problems: []string{
				"FABRIC_PEER_ENDPOINT is required", "FABRIC_PEER_TLS_CA is required",
				"FABRIC_MSP_ID is required", "FABRIC_CERT is required", "FABRIC_KEY is required",
				"FABRIC_CHAINCODE is required", "ALLOWED_ORIGINS is required",
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := LoadService(env(serviceBase, tt.override))
			assertLoad(t, got, err, tt.want, tt.problems)
		})
	}
}
