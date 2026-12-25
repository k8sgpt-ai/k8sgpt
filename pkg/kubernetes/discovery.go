/*
Copyright 2026 The K8sGPT Authors.
Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at
    http://www.apache.org/licenses/LICENSE-2.0
Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.
*/

package kubernetes

import (
	"github.com/fatih/color"
	"k8s.io/client-go/discovery"
)

// HasAPIGroup reports whether discovery returned groupName. A failed discovery
// of an unrelated group does not hide groups that were returned successfully.
// When a group has at least one successfully discovered version, it remains
// available in the returned APIGroup list even if another version failed.
func HasAPIGroup(client discovery.DiscoveryInterface, groupName string) bool {
	groups, _, err := client.ServerGroupsAndResources()
	_, partial := discovery.GroupDiscoveryFailedErrorGroups(err)
	if err != nil && !partial {
		color.Red("Error initialising discovery client: %v", err)
		return false
	}

	for _, group := range groups {
		if group != nil && group.Name == groupName {
			return true
		}
	}

	return false
}
